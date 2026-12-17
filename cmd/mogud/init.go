package main

import (
	"bufio"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
)

func runInit(args []string, in io.Reader, out, stderr io.Writer) error {
	flags := flag.NewFlagSet("mogud init", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dirFlag := flags.String("state-dir", "", "private mogu daemon state directory")
	backend := flags.String("backend", "", "backends to enable: pi, codex, or pi,codex")
	defaultID := flags.String("default", "", "default backend ID (defaults to the first enabled backend)")
	dryRun := flags.Bool("dry-run", false, "print configuration without writing it (defaults to pi)")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("init takes no positional arguments")
	}

	selection, primary := *backend, *defaultID
	interactive := selection == "" && !*dryRun
	input := bufio.NewReaderSize(in, 256)
	if interactive {
		choice, err := initAnswer(input, stderr, "Choose backends [1] Pi, [2] Codex, [3] Pi and Codex (default 1): ")
		if err != nil {
			return err
		}
		switch choice {
		case "", "1":
			selection = "pi"
		case "2":
			selection = "codex"
		case "3":
			selection = "pi,codex"
			if primary == "" {
				primary, err = initAnswer(input, stderr, "Default backend [pi/codex] (default pi): ")
				if err != nil {
					return err
				}
			}
		default:
			return errors.New("choose 1, 2, or 3")
		}
	}
	if selection == "" {
		selection = "pi"
	}
	config, err := initialConfig(selection, primary)
	if err != nil {
		return err
	}
	if *dryRun {
		_, err = out.Write(config)
		return err
	}

	dir, err := stateDir(*dirFlag)
	if err != nil {
		return err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, proto.DaemonConfigFile)
	if interactive {
		answer, err := initAnswer(input, stderr, fmt.Sprintf("Create %q? [y/N]: ", path))
		if err != nil {
			return err
		}
		if !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes") {
			fmt.Fprintln(stderr, "No configuration written.")
			return nil
		}
	}
	if err := writeInitialConfig(dir, config); err != nil {
		return err
	}
	fmt.Fprintf(out, "Created %q.\nRun mogud doctor with the same state directory, then start or restart mogud.\n", path)
	return nil
}

func initAnswer(in *bufio.Reader, out io.Writer, prompt string) (string, error) {
	fmt.Fprint(out, prompt)
	answer, err := in.ReadSlice('\n')
	switch {
	case errors.Is(err, io.EOF):
		return "", errors.New("initialization cancelled: input ended; use --backend for non-interactive setup")
	case errors.Is(err, bufio.ErrBufferFull):
		return "", errors.New("initialization answer is too long")
	case err != nil:
		return "", err
	}
	return strings.TrimSpace(string(answer)), nil
}

func initialConfig(selection, primary string) ([]byte, error) {
	pi := daemon.BackendConfig{ID: "pi", Driver: "pi", Name: "Pi", Enabled: true}
	codex := daemon.BackendConfig{ID: "codex", Driver: "codex", Name: "Codex App Server", Enabled: true}
	var backends []daemon.BackendConfig
	switch selection {
	case "pi":
		backends = []daemon.BackendConfig{pi}
	case "codex":
		backends = []daemon.BackendConfig{codex}
	case "pi,codex":
		backends = []daemon.BackendConfig{pi, codex}
	default:
		return nil, errors.New("--backend must be pi, codex, or pi,codex")
	}
	if primary == "" {
		primary = backends[0].ID
	}
	for _, b := range backends {
		if b.ID == primary {
			config := struct {
				Backends       []daemon.BackendConfig `json:"backends"`
				DefaultBackend string                 `json:"defaultBackend"`
			}{Backends: backends, DefaultBackend: primary}
			data, err := json.MarshalIndent(config, "", "  ")
			return append(data, '\n'), err
		}
	}
	return nil, errors.New("--default must name an enabled backend")
}

func privateStateDir(st os.FileInfo) bool {
	return st.IsDir() && st.Mode().Perm() == 0700 && ownedByUs(st)
}

func prepareStateDir(dir string) (os.FileInfo, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !privateStateDir(st) {
		return nil, errors.New("state directory must be private (0700), owned by this user, and not a symlink")
	}
	return st, nil
}

func writeInitialConfig(dir string, data []byte) error {
	st, err := prepareStateDir(dir)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(st, opened) || !privateStateDir(opened) {
		return errors.New("state directory changed while opening it")
	}

	// Close the complete file before linking it into place. Link never replaces
	// an existing entry, even for concurrent initializers or a dangling symlink.
	name := ".mogud-init-" + rand.Text()
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(name)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := root.Link(name, proto.DaemonConfigFile); errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%q already exists; edit it directly (nothing was overwritten)", filepath.Join(dir, proto.DaemonConfigFile))
	} else {
		return err
	}
}
