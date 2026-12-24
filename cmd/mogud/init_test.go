package main

import (
	"bufio"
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

	"github.com/yaocccc/mogu/internal/require"
)

func TestInitDryRun(t *testing.T) {
	pi := daemon.BackendConfig{ID: "pi", Driver: "pi", Name: "Pi", Enabled: true}
	codex := daemon.BackendConfig{ID: "codex", Driver: "codex", Name: "Codex App Server", Enabled: true}
	agy := daemon.BackendConfig{ID: "agy", Driver: "agy", Name: "Antigravity CLI", Enabled: true}
	for _, tc := range []struct {
		name     string
		backends []daemon.BackendConfig
		primary  string
		args     []string
	}{
		{"implicit Pi", []daemon.BackendConfig{pi}, "pi", nil},
		{"explicit Pi", []daemon.BackendConfig{pi}, "pi", []string{"--backend", "pi"}},
		{"Codex only", []daemon.BackendConfig{codex}, "codex", []string{"--backend", "codex"}},
		{"AGY only", []daemon.BackendConfig{agy}, "agy", []string{"--backend", "agy"}},
		{"both default Pi", []daemon.BackendConfig{pi, codex}, "pi", []string{"--backend", "pi,codex"}},
		{"both default Codex", []daemon.BackendConfig{pi, codex}, "codex", []string{"--backend", "pi,codex", "--default", "codex"}},
		{"all three", []daemon.BackendConfig{pi, codex, agy}, "pi", []string{"--backend", "pi,codex,agy"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := filepath.Join(t.TempDir(), "absent")
			var out, stderr bytes.Buffer
			args := append([]string{"--state-dir", state, "--dry-run"}, tc.args...)
			if err := runInit(args, strings.NewReader(""), &out, &stderr); err != nil || stderr.Len() != 0 {
				t.Fatalf("dry-run: %v, stderr: %s", err, &stderr)
			}
			var got daemon.FileConfig
			require.NoError(t, json.Unmarshal(out.Bytes(), &got))
			require.Thatf(t, got.DefaultBackend == tc.primary && slices.Equal(got.Backends, tc.backends), "unexpected generated configuration: %s", &out)
			initAssertMissing(t, state)
		})
	}
}

func TestInitSelectionOrder(t *testing.T) {
	var out bytes.Buffer
	require.NoError(t, runInit([]string{"--dry-run", "--backend", "codex,pi"}, nil, &out, io.Discard))
	var got daemon.FileConfig
	require.NoError(t, json.Unmarshal(out.Bytes(), &got))
	require.That(t, got.DefaultBackend == "codex" && len(got.Backends) == 2 &&
		got.Backends[0].ID == "codex" && got.Backends[1].ID == "pi", got)
}

func TestInitAdditionalChoices(t *testing.T) {
	available := []daemon.BackendConfig{
		{ID: "first", Driver: "first", Enabled: true},
		{ID: "second", Driver: "second", Enabled: true},
		{ID: "extra", Driver: "extra", Name: "Example", Enabled: true},
	}
	for input, want := range map[string][]daemon.BackendConfig{
		"3": available[:2], "4": available[2:], "first,second,extra": available,
		"extra,first": {available[2], available[0]},
	} {
		var prompt bytes.Buffer
		choice, err := chooseBackends(bufio.NewReader(strings.NewReader(input+"\n")), &prompt, available)
		require.NoError(t, err)
		require.That(t, strings.Contains(prompt.String(), "Example (extra)"), prompt.String())
		got, err := selectBackends(available, strings.Split(choice, ","))
		require.NoError(t, err)
		require.That(t, slices.Equal(got, want), input, got)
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
		{"AGY", "4\ny\n", "agy", false},
		{"custom combination", "codex,pi\npi\ny\n", "pi", false},
		{"cancel", "1\nno\n", "", false},
		{"EOF before choice", "", "", true},
		{"EOF before confirmation", "1\n", "", true},
		{"oversized answer", strings.Repeat("y", 1024), "", true},
		{"invalid choice", "5\n", "", true},
		{"invalid default", "3\nother\ny\n", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := filepath.Join(t.TempDir(), "state")
			err := runInit([]string{"--state-dir", state}, strings.NewReader(tc.input), io.Discard, io.Discard)
			require.Thatf(t, (err != nil) == tc.wantError, "unexpected error: %v", err)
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
			require.NoError(t, os.Mkdir(state, 0700))
			var err error
			switch kind {
			case "file":
				err = os.WriteFile(path, []byte("existing\n"), 0600)
			case "symlink":
				err = os.Symlink(target, path)
			case "public directory":
				err = os.Chmod(state, 0755)
			case "directory symlink":
				require.NoError(t, os.Rename(state, target))
				err = os.Symlink(target, state)
			}
			require.NoError(t, err)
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
	for _, args := range [][]string{{"--backend", "unknown"}, {"--backend", "pi,pi"}, {"--backend", "pi,"}, {"--backend", "pi", "--default", "codex"}, {"extra"}} {
		state := filepath.Join(t.TempDir(), "absent")
		err := runInit(append([]string{"--state-dir", state}, args...), nil, io.Discard, io.Discard)
		require.Thatf(t, err != nil, "accepted %v", args)
		initAssertMissing(t, state)
	}
}

func TestInitStateDir(t *testing.T) {
	parent := t.TempDir()
	state := filepath.Join(parent, "from-env")
	t.Setenv("MOGU_STATE_DIR", state)
	override := filepath.Join(parent, "from-flag")
	require.NoError(t, runInit([]string{"--state-dir", override, "--backend", "pi"}, nil, io.Discard, io.Discard))
	initAssertConfig(t, override, "pi")
	initAssertMissing(t, state)
	require.NoError(t, runInit([]string{"--backend", "codex"}, nil, io.Discard, io.Discard))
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
	require.Thatf(t, len(results) == 1, "got %d successful initializations, want 1", len(results))
	initAssertConfig(t, state, <-results)
}

func initAssertMissing(t *testing.T, path string) {
	t.Helper()
	_, err := os.Lstat(path)
	require.Thatf(t, errors.Is(err, os.ErrNotExist), "expected no entry at %s: %v", path, err)
}

func initAssertConfig(t *testing.T, state, primary string) {
	t.Helper()
	for path, want := range map[string]os.FileMode{state: 0700, filepath.Join(state, proto.DaemonConfigFile): 0600} {
		st, err := os.Lstat(path)
		require.NoError(t, err)
		require.Thatf(t, st.Mode().Perm() == want, "mode of %s = %o; want %o", path, st.Mode().Perm(), want)
	}
	config, err := daemon.LoadConfig(state)
	require.NoError(t, err)
	require.Thatf(t, config.DefaultBackend == primary && len(config.Plugins) == 0, "unexpected default or plugins: %q, %v", config.DefaultBackend, config.Plugins)
	files, err := os.ReadDir(state)
	require.Thatf(t, err == nil && len(files) == 1 && files[0].Name() == proto.DaemonConfigFile, "unexpected state files: %v, %v", files, err)
}
