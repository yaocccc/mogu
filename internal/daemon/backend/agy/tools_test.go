package agy_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func templateJSON(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("hooks.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeHooks(t *testing.T, root, data string) {
	t.Helper()
	dir := filepath.Join(filepath.Dir(root), "config")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hooks.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestToolHookCommand(t *testing.T) {
	var config map[string]map[string][]struct {
		Matcher string
		Hooks   []struct{ Type, Command string }
	}
	if err := json.Unmarshal([]byte(templateJSON(t)), &config); err != nil {
		t.Fatal(err)
	}
	rules := config["mogu-tools"]["PreToolUse"]
	if len(config) != 1 || len(rules) != 1 || rules[0].Matcher != ".*" || len(rules[0].Hooks) != 1 || rules[0].Hooks[0].Type != "command" {
		t.Fatal("invalid PreToolUse template")
	}
	for _, tc := range []struct {
		tools, input string
		deny         bool
	}{
		{"Read,Write", `{"toolCall":{"name":"Write"}}`, true},
		{"plugin.Run:extra,read_file", `{"toolCall":{"name":"plugin.Run:extra"}}`, true},
		{"plugin.Run:extra", `{"toolCall":{"name":"plugin.run:extra"}}`, false},
		{"Read", `{"toolCall":{"name":"read"}}`, false},
		{"ReadMore", `{"toolCall":{"name":"Read"}}`, false},
		{"Read", `{"name":"Read"}`, false},
		{"Read", `{"toolCall":{"name":""}}`, false},
		{"Read", `invalid`, false},
		{"", `{"toolCall":{"name":"Read"}}`, false},
	} {
		cmd := exec.Command("sh", "-c", rules[0].Hooks[0].Command)
		path := os.Getenv("PATH")
		if tc.tools == "" {
			path = t.TempDir()
		}
		cmd.Env = []string{"PATH=" + path, "MOGU_AGY_DISABLED_TOOLS=" + tc.tools}
		cmd.Stdin = strings.NewReader(tc.input)
		out, err := cmd.CombinedOutput()
		var response map[string]string
		if err != nil || json.Unmarshal(out, &response) != nil || response == nil {
			t.Fatalf("hook output %q, err = %v", out, err)
		}
		if tc.deny {
			if len(response) != 2 || response["decision"] != "deny" || response["reason"] == "" || strings.Contains(response["reason"], "Write") {
				t.Errorf("unexpected denial: %s", out)
			}
		} else if len(response) != 0 {
			t.Errorf("unexpected decision: %s", out)
		}
	}
}

func TestToolHookDetection(t *testing.T) {
	d, _ := hookFixture(t)
	require.That(t, !d.ToolHookEnabled(), "missing config enabled")
	var config map[string]any
	require.NoError(t, json.Unmarshal([]byte(templateJSON(t)), &config))
	config["other"] = true
	data, err := json.Marshal(config)
	require.NoError(t, err)
	valid := string(data)
	writeHooks(t, d.StorageRoot(), valid)
	require.That(t, d.ToolHookEnabled(), "matching hook not detected")
	for _, bad := range []string{"{}", valid + "!", strings.Replace(valid, "python3", "other", 1),
		strings.Replace(valid, `"PreToolUse"`, `"disabled":true,"PreToolUse"`, 1), valid + strings.Repeat(" ", 1<<20)} {
		writeHooks(t, d.StorageRoot(), bad)
		fresh, err := agy.New(agy.Config{Root: d.StorageRoot()})
		require.NoError(t, err)
		require.That(t, !fresh.ToolHookEnabled() && !d.ToolHookEnabled(), "invalid config enabled on a new or existing driver")
		require.NoError(t, fresh.Close())
	}
}

func TestToolHookWriter(t *testing.T) {
	_, root, cwd := newTestDriver(t)
	bin := filepath.Join(cwd, "writer")
	const wrapper = `#!/bin/sh
printf '%s\n' "${MOGU_AGY_DISABLED_TOOLS-unset}" >> snapshot
exec "$FAKE_BIN" "$@"
`
	if err := os.WriteFile(bin, []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_BIN", fakeAgyBin(t))
	t.Setenv("MOGU_AGY_DISABLED_TOOLS", "inherited")
	d, err := agy.New(agy.Config{Bin: bin, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	open := func(resume *driver.NativeKey, tools ...string) driver.NativeKey {
		t.Helper()
		b, err := d.Open(t.Context(), driver.OpenRequest{CWD: cwd, Resume: resume, DisabledTools: tools})
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		return b.Source().Key
	}
	open(nil, "Read")
	writeHooks(t, root, templateJSON(t))
	key := open(nil, "Read", "Write")
	open(&key, "Write")
	open(nil)
	if changed, err := d.SetToolHook(false); err != nil || !changed {
		t.Fatalf("uninstall: changed=%v err=%v", changed, err)
	}
	open(nil, "Read")
	if got, err := os.ReadFile(filepath.Join(cwd, "snapshot")); err != nil || string(got) != "\nRead,Write\nWrite\n\n\n" {
		t.Fatalf("writer snapshot = %q, err = %v", got, err)
	}
}
