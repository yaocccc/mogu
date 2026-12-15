package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
)

func TestInitDryRun(t *testing.T) {
	for _, tc := range []struct {
		name, example, primary string
		args                   []string
	}{
		{"implicit Pi", "pi-only.json", "pi", nil},
		{"explicit Pi", "pi-only.json", "pi", []string{"--backend", "pi"}},
		{"Codex only", "codex-only.json", "codex", []string{"--backend", "codex"}},
		{"both default Pi", "pi-and-codex.json", "pi", []string{"--backend", "pi,codex"}},
		{"both default Codex", "pi-and-codex.json", "codex", []string{"--backend", "pi,codex", "--default", "codex"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := filepath.Join(t.TempDir(), "absent")
			var out, stderr bytes.Buffer
			args := append([]string{"--state-dir", state, "--dry-run"}, tc.args...)
			if err := runInit(args, strings.NewReader(""), &out, &stderr); err != nil || stderr.Len() != 0 {
				t.Fatalf("dry-run: %v, stderr: %s", err, &stderr)
			}
			var got, example daemon.FileConfig
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join("..", "..", "examples", "backends", tc.example))
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &example); err != nil {
				t.Fatal(err)
			}
			if got.DefaultBackend != tc.primary || !slices.Equal(got.Backends, example.Backends) {
				t.Fatalf("unexpected generated configuration: %s", &out)
			}
			initAssertMissing(t, state)
		})
	}
}

func TestInitInteractive(t *testing.T) {
	for _, tc := range []struct {
		name, input, primary string
		wantError            bool
	}{
		{"Pi", "\ny\n", "pi", false},
		{"Codex", "2\nYES\n", "codex", false},
		{"both, choose Codex", "3\ncodex\ny\n", "codex", false},
		{"cancel", "1\nno\n", "", false},
		{"EOF before choice", "", "", true},
		{"EOF before confirmation", "1\n", "", true},
		{"oversized answer", strings.Repeat("y", 1024), "", true},
		{"invalid choice", "4\n", "", true},
		{"invalid default", "3\nother\ny\n", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := filepath.Join(t.TempDir(), "state")
			err := runInit([]string{"--state-dir", state}, strings.NewReader(tc.input), io.Discard, io.Discard)
			if (err != nil) != tc.wantError {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.primary == "" {
				initAssertMissing(t, state)
				return
			}
			initAssertConfig(t, state, tc.primary)
		})
	}
}

func TestInitProtectsExistingState(t *testing.T) {
	for _, kind := range []string{"file", "symlink", "public directory", "directory symlink"} {
		t.Run(kind, func(t *testing.T) {
			parent := t.TempDir()
			state := filepath.Join(parent, "state")
			target := filepath.Join(parent, "target")
			path := filepath.Join(state, proto.DaemonConfigFile)
			if err := os.Mkdir(state, 0700); err != nil {
				t.Fatal(err)
			}
			var err error
			switch kind {
			case "file":
				err = os.WriteFile(path, []byte("existing\n"), 0600)
			case "symlink":
				err = os.Symlink(target, path)
			case "public directory":
				err = os.Chmod(state, 0755)
			case "directory symlink":
				if err := os.Rename(state, target); err != nil {
					t.Fatal(err)
				}
				err = os.Symlink(target, state)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := runInit([]string{"--state-dir", state, "--backend", "codex"}, nil, io.Discard, io.Discard); err == nil {
				t.Fatalf("init accepted %s", kind)
			}
			switch kind {
			case "file":
				if data, err := os.ReadFile(path); err != nil || string(data) != "existing\n" {
					t.Fatalf("changed existing file: %q, %v", data, err)
				}
			case "symlink":
				if got, err := os.Readlink(path); err != nil || got != target {
					t.Fatalf("changed symlink: %q, %v", got, err)
				}
				initAssertMissing(t, target)
			default:
				initAssertMissing(t, path)
			}
		})
	}
}

func TestInitInvalidFlags(t *testing.T) {
	for _, args := range [][]string{{"--backend", "unknown"}, {"--backend", "pi", "--default", "codex"}, {"extra"}} {
		state := filepath.Join(t.TempDir(), "absent")
		if err := runInit(append([]string{"--state-dir", state}, args...), nil, io.Discard, io.Discard); err == nil {
			t.Fatalf("accepted %v", args)
		}
		initAssertMissing(t, state)
	}
}

func TestInitStateDir(t *testing.T) {
	parent := t.TempDir()
	state := filepath.Join(parent, "from-env")
	t.Setenv("MOGU_STATE_DIR", state)
	override := filepath.Join(parent, "from-flag")
	if err := runInit([]string{"--state-dir", override, "--backend", "pi"}, nil, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	initAssertConfig(t, override, "pi")
	initAssertMissing(t, state)
	if err := runInit([]string{"--backend", "codex"}, nil, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	initAssertConfig(t, state, "codex")
}

func TestInitConcurrent(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	results := make(chan string, 2)
	var wg sync.WaitGroup
	for _, backend := range []string{"pi", "codex"} {
		wg.Go(func() {
			err := runInit([]string{"--state-dir", state, "--backend", backend}, nil, io.Discard, io.Discard)
			switch {
			case err == nil:
				results <- backend
			case !strings.Contains(err.Error(), "already exists"):
				t.Errorf("init %s: %v", backend, err)
			}
		})
	}
	wg.Wait()
	if len(results) != 1 {
		t.Fatalf("got %d successful initializations, want 1", len(results))
	}
	initAssertConfig(t, state, <-results)
}

func initAssertMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no entry at %s: %v", path, err)
	}
}

func initAssertConfig(t *testing.T, state, primary string) {
	t.Helper()
	for path, want := range map[string]os.FileMode{state: 0700, filepath.Join(state, proto.DaemonConfigFile): 0600} {
		st, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != want {
			t.Fatalf("mode of %s = %o; want %o", path, st.Mode().Perm(), want)
		}
	}
	config, err := daemon.LoadConfig(state)
	if err != nil {
		t.Fatal(err)
	}
	if config.DefaultBackend != primary || len(config.Plugins) != 0 {
		t.Fatalf("unexpected default or plugins: %q, %v", config.DefaultBackend, config.Plugins)
	}
	files, err := os.ReadDir(state)
	if err != nil || len(files) != 1 || files[0].Name() != proto.DaemonConfigFile {
		t.Fatalf("unexpected state files: %v, %v", files, err)
	}
}
