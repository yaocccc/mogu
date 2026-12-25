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
	root := filepath.Join(t.TempDir(), "custom")
	newDriver := func() *agy.Driver {
		d, err := agy.New(agy.Config{Root: root})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if newDriver().ToolHookEnabled() {
		t.Fatal("missing config enabled")
	}
	var config map[string]any
	if err := json.Unmarshal([]byte(templateJSON(t)), &config); err != nil {
		t.Fatal(err)
	}
	config["other"] = true
	data, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	valid := string(data)
	writeHooks(t, root, valid)
	d := newDriver()
	if !d.ToolHookEnabled() {
		t.Fatal("matching hook not detected")
	}
	t.Run("missing python", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		if newDriver().ToolHookEnabled() {
			t.Fatal("enabled without python")
		}
	})
	for _, bad := range []string{"{}", valid + "!", strings.Replace(valid, "python3", "other", 1), strings.Replace(valid, `"PreToolUse"`, `"disabled":true,"PreToolUse"`, 1), valid + strings.Repeat(" ", 1<<20)} {
		writeHooks(t, root, bad)
		if newDriver().ToolHookEnabled() || !d.ToolHookEnabled() {
			t.Fatal("invalid config enabled or snapshot changed")
		}
	}
	t.Run("symlink hooks rejected", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "real-hooks.json")
		if err := os.WriteFile(target, []byte(valid), 0o600); err != nil {
			t.Fatal(err)
		}
		hooksPath := filepath.Join(filepath.Dir(root), "config", "hooks.json")
		if err := os.Remove(hooksPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, hooksPath); err != nil {
			t.Fatal(err)
		}
		if newDriver().ToolHookEnabled() {
			t.Fatal("symlinked hooks.json enabled")
		}
	})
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
	open := func(resume *driver.NativeKey, tools ...string) driver.NativeKey {
		t.Helper()
		d, err := agy.New(agy.Config{Bin: bin, Root: root})
		if err != nil {
			t.Fatal(err)
		}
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
	if got, err := os.ReadFile(filepath.Join(cwd, "snapshot")); err != nil || string(got) != "\nRead,Write\nWrite\n\n" {
		t.Fatalf("writer snapshot = %q, err = %v", got, err)
	}
}
