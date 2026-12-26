package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// bookmarkDir points the client state directory at a fresh temporary directory.
func bookmarkDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(proto.EnvStateDir, dir)
	return dir
}

// requireMalformedKept writes each body to path, then checks that every op
// fails and the file is left byte-for-byte unchanged.
func requireMalformedKept(t *testing.T, path string, bodies []string, ops ...func() error) {
	t.Helper()
	for _, body := range bodies {
		require.NoError(t, os.WriteFile(path, []byte(body), 0600))
		for i, op := range ops {
			if op() == nil {
				t.Errorf("%s: op %d succeeded", body, i)
			}
		}
		if data, _ := os.ReadFile(path); string(data) != body {
			t.Errorf("%s overwritten with %s", body, data)
		}
	}
}

func TestNormalizeDaemonURL(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"ws://Host.Example:7777": "ws://host.example:7777",
		"  WSS://h/mogu/  ":      "wss://h/mogu/",
		"ws://h":                 "ws://h",
		"ws://[::1]:9000/ws":     "ws://[::1]:9000/ws",
		"ws://h/a%20b":           "ws://h/a%20b",
	} {
		if got, err := normalizeDaemonURL(in); err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "http://h", "h:7777", "ws://", "ws://:80", "ws://h:", "ws://h:0", "ws://h:70000", "ws://h:x",
		"ws://user:secret@h", "ws://h/?token=secret", "ws://h/#secret", "ws://h/?", "ws://h/a b",
		"ws://h/\x1b[2J", "ws://h/%00", "ws:h", "ws://h\t/",
	} {
		got, err := normalizeDaemonURL(in)
		if err == nil {
			t.Errorf("%q accepted as %q", in, got)
			continue
		}
		if err != errDaemonURL || strings.Contains(err.Error(), "secret") {
			t.Errorf("%q: error echoes input: %v", in, err)
		}
	}
}

func TestDaemonBookmarksSaveAndDedupe(t *testing.T) {
	dir := bookmarkDir(t)
	if list, err := ReadPreferences().DaemonBookmarks(); err != nil || len(list) != 0 {
		t.Fatalf("missing file: %v %v", list, err)
	}
	path := filepath.Join(dir, "tui.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"theme":"gradient-classic","linkClick":"copy"}`), 0600))
	if list, err := ReadPreferences().DaemonBookmarks(); err != nil || len(list) != 0 {
		t.Fatalf("missing key: %v %v", list, err)
	}
	for _, raw := range []string{"ws://Box:7777/", "WS://box:7777/", "ws://box:7777", "wss://other/mogu"} {
		if err := AddDaemonBookmark(raw); err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
	}
	if err := AddDaemonBookmark("ws://box/?token=secret"); err == nil {
		t.Fatal("query accepted")
	}
	want := []string{"ws://box:7777/", "ws://box:7777", "wss://other/mogu"}
	if list, err := ReadPreferences().DaemonBookmarks(); err != nil || !reflect.DeepEqual(list, want) {
		t.Fatalf("got %v %v, want %v", list, err, want)
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Thatf(t, !strings.Contains(string(data), "secret") && !strings.Contains(string(data), "token"), "credential written: %s", data)
	var prefs map[string]any
	if err = json.Unmarshal(data, &prefs); err != nil || prefs["theme"] != "gradient-classic" || prefs["linkClick"] != "copy" {
		t.Fatalf("other preferences lost: %s", data)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("mode %v %v", info.Mode(), err)
	}
}

// Malformed files, keys or entries are reported and never overwritten.
func TestDaemonBookmarksMalformedKept(t *testing.T) {
	requireMalformedKept(t, filepath.Join(bookmarkDir(t), "tui.json"), []string{
		`{"theme":`,
		`{"daemonBookmarks":"ws://h"}`,
		`{"daemonBookmarks":["ws://h", 3]}`,
		`{"daemonBookmarks":["ws://h","http://x"]}`,
		`{"DaemonBookmarks":["ws://u:p@h"]}`,
	}, func() error { _, err := ReadPreferences().DaemonBookmarks(); return err }, func() error { return AddDaemonBookmark("ws://new:1") })
}

// The key is matched case-insensitively and replaced, not duplicated.
func TestDaemonBookmarksKeyCase(t *testing.T) {
	dir := bookmarkDir(t)
	path := filepath.Join(dir, "tui.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"DaemonBookmarks":["ws://a"]}`), 0600))
	require.NoError(t, AddDaemonBookmark("ws://b"))
	data, _ := os.ReadFile(path)
	var prefs map[string]json.RawMessage
	err := json.Unmarshal(data, &prefs)
	require.Thatf(t, err == nil && len(prefs) == 1 && string(prefs[daemonBookmarksKey]) != "", "keys %s", data)
	list, _ := ReadPreferences().DaemonBookmarks()
	require.That(t, reflect.DeepEqual(list, []string{"ws://a", "ws://b"}), list)
}

func TestRemoveDaemonBookmark(t *testing.T) {
	dir := bookmarkDir(t)
	path := filepath.Join(dir, "tui.json")
	body := `{"theme":"gradient-classic","daemonBookmarks":["ws://a:1","ws://b:2/","ws://b:2/ws","ws://c:3"],` +
		`"daemonAliases":{"local":"Home","ws://a:1/ws":"A","ws://b:2/ws":"B","ws://c:3/ws":"C"}}`
	require.NoError(t, os.WriteFile(path, []byte(body), 0600))
	// Missing: no write at all.
	require.NoError(t, RemoveDaemonBookmark("ws://zzz:9"))
	if data, _ := os.ReadFile(path); string(data) != body {
		t.Fatalf("missing address rewrote the file: %s", data)
	}
	// Removing one of two addresses of the same endpoint keeps its name.
	require.NoError(t, RemoveDaemonBookmark("WS://B:2/"))
	a, _ := DaemonAliases()
	require.Thatf(t, a["ws://b:2/ws"] == "B", "shared endpoint name cleared: %v", a)
	// Removing the last address of an endpoint removes only its name.
	require.NoError(t, RemoveDaemonBookmark("ws://a:1"))
	list, _ := ReadPreferences().DaemonBookmarks()
	aliases, _ := DaemonAliases()
	require.That(t, reflect.DeepEqual(list, []string{"ws://b:2/ws", "ws://c:3"}), list)
	require.That(t, reflect.DeepEqual(aliases, map[string]string{"local": "Home", "ws://b:2/ws": "B", "ws://c:3/ws": "C"}), aliases)
	data, _ := os.ReadFile(path)
	var prefs map[string]json.RawMessage
	require.Thatf(t, json.Unmarshal(data, &prefs) == nil && string(prefs["theme"]) == `"gradient-classic"`, "other keys lost: %s", data)
	if info, _ := os.Stat(path); info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
	// No alias key is created when the endpoint was not named.
	require.NoError(t, os.WriteFile(path, []byte(`{"daemonBookmarks":["ws://x"]}`), 0600))
	require.NoError(t, RemoveDaemonBookmark("ws://x"))
	if data, _ := os.ReadFile(path); strings.Contains(string(data), "daemonAliases") {
		t.Fatalf("alias key created: %s", data)
	}
}

func TestRemoveDaemonBookmarkMalformedKept(t *testing.T) {
	requireMalformedKept(t, filepath.Join(bookmarkDir(t), "tui.json"), []string{
		`{"daemonBookmarks":["ws://a"],"daemonAliases":[1]}`,
		`{"daemonBookmarks":"ws://a"}`,
		`{"daemonBookmarks":["ws://a"],`,
	}, func() error { return RemoveDaemonBookmark("ws://a") })
	err := RemoveDaemonBookmark("ws://h/?token=secret")
	require.That(t, err == errDaemonURL, err)
}
