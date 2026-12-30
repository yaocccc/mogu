package agy_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy"
	"github.com/yaocccc/mogu/internal/require"
)

func hookFixture(t *testing.T) (*agy.Driver, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "native", "store")
	d, err := agy.New(agy.Config{Root: root})
	require.NoError(t, err)
	t.Cleanup(func() { d.Close() })
	return d, filepath.Join(filepath.Dir(root), "config", "hooks.json")
}

func TestToolHookMergeAndBackup(t *testing.T) {
	d, path := hookFixture(t)
	original := "{\n  \"z\": 9007199254740993, \"a\": {\"nested\": [true, false]}\n}\n"
	writeHooks(t, d.StorageRoot(), original)
	read := func(file string) string {
		t.Helper()
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		info, err := os.Stat(file)
		require.NoError(t, err)
		require.That(t, info.Mode().Perm() == 0600, info.Mode())
		return string(data)
	}
	for i, install := range []bool{true, false} {
		before := read(path)
		for _, want := range []bool{true, false} {
			changed, err := d.SetToolHook(install)
			require.NoError(t, err)
			require.That(t, changed == want && d.ToolHookEnabled() == install, changed, d.ToolHookStatus())
		}
		backups, err := filepath.Glob(path + ".mogu-*.bak")
		require.NoError(t, err)
		require.That(t, len(backups) == i+1, backups)
		found := false
		for _, backup := range backups {
			if read(backup) == before {
				found = true
			}
		}
		require.That(t, found, "missing byte-for-byte backup")
		data := read(path)
		require.That(t, json.Valid([]byte(data)) && strings.Contains(data, strings.Trim(original, "{}\n ")), data)
		require.That(t, strings.Contains(data, `"mogu-tools"`) == install, data)
	}
}

func TestToolHookRemoveOnlyMatchingEntry(t *testing.T) {
	d, path := hookFixture(t)
	entry := strings.TrimSpace(templateJSON(t))
	entry = entry[1 : len(entry)-1]
	for _, obj := range []string{entry, entry + ` , "z":1`, `"a":0, ` + entry + `, "z":1`, `"a":0, ` + entry} {
		writeHooks(t, d.StorageRoot(), "{ "+obj+" }")
		changed, err := d.SetToolHook(false)
		require.NoError(t, err)
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var got map[string]int
		require.NoError(t, json.Unmarshal(data, &got))
		_, a := got["a"]
		z, last := got["z"]
		require.That(t, changed && got != nil && a == strings.Contains(obj, `"a"`) && last == strings.Contains(obj, `"z"`) && (!last || z == 1), string(data))
	}
}

func TestToolHookRefuseUnsafeChanges(t *testing.T) {
	for _, tc := range []struct{ name, data, problem string }{
		{"invalid", `{"broken":`, "unavailable"},
		{"null", `null`, "unavailable"},
		{"array", `[]`, "unavailable"},
		{"duplicate", `{"other":1,"other":2}`, "unavailable"},
		{"conflict", `{"mogu-tools": {"custom":true}}`, "conflict"},
		{"alias", `{"Mogu-Tools": null}`, "conflict"},
		{"oversize", `{}` + strings.Repeat(" ", 1<<20), "unavailable"},
		{"group writable", `{}`, "unavailable"},
		{"symlink", templateJSON(t), "unavailable"},
		{"symlink directory", `{}`, "unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, path := hookFixture(t)
			writeHooks(t, d.StorageRoot(), tc.data)
			switch tc.name {
			case "group writable":
				require.NoError(t, os.Chmod(path, 0660))
			case "symlink", "symlink directory":
				link := path
				if tc.name == "symlink directory" {
					link = filepath.Dir(path)
				}
				require.NoError(t, os.Rename(link, link+".real"))
				require.NoError(t, os.Symlink(link+".real", link))
			}
			s := d.ToolHookStatus()
			require.That(t, !s.Installed && s.Problem == tc.problem && !d.ToolHookEnabled(), s)
			for _, install := range []bool{true, false} {
				changed, err := d.SetToolHook(install)
				require.That(t, err != nil && !changed, err)
			}
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			require.That(t, string(data) == tc.data)
			files, err := os.ReadDir(filepath.Dir(path))
			require.NoError(t, err)
			for _, f := range files {
				require.That(t, f.Name() == "hooks.json" || f.Name() == "hooks.json.real", f.Name())
			}
		})
	}
}

func TestToolHookMissingRuntime(t *testing.T) {
	d, path := hookFixture(t)
	t.Setenv("PATH", t.TempDir())
	changed, err := d.SetToolHook(true)
	require.That(t, err != nil && !changed)
	_, err = os.Stat(filepath.Dir(path))
	require.That(t, os.IsNotExist(err), err)
	writeHooks(t, d.StorageRoot(), templateJSON(t))
	s := d.ToolHookStatus()
	require.That(t, s.Installed && s.Problem == "runtime_missing" && !d.ToolHookEnabled(), s)
	changed, err = d.SetToolHook(false)
	require.NoError(t, err)
	require.That(t, changed && !d.ToolHookStatus().Installed)
}
