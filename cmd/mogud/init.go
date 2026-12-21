package main

import (
	"bufio"
	"cmp"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
)

func runInit(args []string, in io.Reader, out, stderr io.Writer) error {
	flags := flag.NewFlagSet("mogud init", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dirFlag := flags.String("state-dir", "", "private mogu daemon state directory")
	available := daemon.AvailableBackends()
	if len(available) == 0 {
		return errors.New("no registered backend drivers")
	}
	ids := make([]string, len(available))
	for i, b := range available {
		ids[i] = b.ID
	}
	backend := flags.String("backend", "", "comma-separated backend IDs to enable: "+strings.Join(ids, ", "))
	defaultID := flags.String("default", "", "default backend ID (defaults to the first enabled backend)")
	dryRun := flags.Bool("dry-run", false, "print configuration without writing it (defaults to "+ids[0]+")")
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
		choice, err := chooseBackends(input, stderr, available)
		if err != nil {
			return err
		}
		selection = choice
	}
	selected := strings.Split(cmp.Or(selection, ids[0]), ",")
	backends, err := selectBackends(available, selected)
	if err != nil {
		return err
	}
	if interactive && len(selected) > 1 && primary == "" {
		primary, err = initAnswer(input, stderr, fmt.Sprintf("Default backend [%s] (default %s): ", strings.Join(selected, "/"), selected[0]))
		if err != nil {
			return err
		}
	}
	config, err := initialConfig(backends, primary)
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

func chooseBackends(in *bufio.Reader, out io.Writer, available []daemon.BackendConfig) (string, error) {
	var options []string
	choices := make(map[string]string)
	add := func(label, selection string) {
		n := strconv.Itoa(len(options) + 1)
		options = append(options, "["+n+"] "+label)
		choices[n] = selection
	}
	for i, b := range available {
		label := b.ID
		if b.Name != "" {
			label = b.Name + " (" + b.ID + ")"
		}
		add(label, b.ID)
		// Keep the two-driver shortcut even when more drivers are linked.
		if i == 1 {
			pair := available[0].ID + "," + b.ID
			add(pair, pair)
		}
	}
	answer, err := initAnswer(in, out, "Choose backends "+strings.Join(options, ", ")+", or comma-separated IDs (default 1): ")
	return cmp.Or(choices[answer], answer), err
}

func selectBackends(available []daemon.BackendConfig, ids []string) ([]daemon.BackendConfig, error) {
	byID := make(map[string]daemon.BackendConfig, len(available))
	for _, b := range available {
		byID[b.ID] = b
	}
	selected := make([]daemon.BackendConfig, 0, len(ids))
	for _, id := range ids {
		b, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("--backend: unknown or duplicate ID %q", id)
		}
		selected = append(selected, b)
		delete(byID, id)
	}
	return selected, nil
}

func initialConfig(backends []daemon.BackendConfig, primary string) ([]byte, error) {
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
