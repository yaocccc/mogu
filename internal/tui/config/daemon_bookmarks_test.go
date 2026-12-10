package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
)

func bookmarkDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(proto.EnvStateDir, dir)
	return dir
}

func TestNormalizeDaemonURL(t *testing.T) {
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
	if list, err := DaemonBookmarks(); err != nil || len(list) != 0 {
		t.Fatalf("missing file: %v %v", list, err)
	}
	path := filepath.Join(dir, "tui.json")
	if err := os.WriteFile(path, []byte(`{"theme":"pi","linkClick":"copy"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if list, err := DaemonBookmarks(); err != nil || len(list) != 0 {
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
	if list, err := DaemonBookmarks(); err != nil || !reflect.DeepEqual(list, want) {
		t.Fatalf("got %v %v, want %v", list, err, want)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "secret") || strings.Contains(string(data), "token") {
		t.Fatalf("credential written: %s", data)
	}
	var prefs map[string]any
	if err = json.Unmarshal(data, &prefs); err != nil || prefs["theme"] != "pi" || prefs["linkClick"] != "copy" {
		t.Fatalf("other preferences lost: %s", data)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("mode %v %v", info.Mode(), err)
	}
}

// Malformed files, keys or entries are reported and never overwritten.
func TestDaemonBookmarksMalformedKept(t *testing.T) {
	dir := bookmarkDir(t)
	path := filepath.Join(dir, "tui.json")
	for _, body := range []string{
		`{"theme":`,
		`{"daemonBookmarks":"ws://h"}`,
		`{"daemonBookmarks":["ws://h", 3]}`,
		`{"daemonBookmarks":["ws://h","http://x"]}`,
		`{"DaemonBookmarks":["ws://u:p@h"]}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if list, err := DaemonBookmarks(); err == nil {
			t.Errorf("%s: read %v without error", body, list)
		}
		if err := AddDaemonBookmark("ws://new:1"); err == nil {
			t.Errorf("%s: add succeeded", body)
		}
		if data, _ := os.ReadFile(path); string(data) != body {
			t.Errorf("%s overwritten with %s", body, data)
		}
	}
}

// The key is matched case-insensitively and replaced, not duplicated.
func TestDaemonBookmarksKeyCase(t *testing.T) {
	dir := bookmarkDir(t)
	path := filepath.Join(dir, "tui.json")
	if err := os.WriteFile(path, []byte(`{"DaemonBookmarks":["ws://a"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := AddDaemonBookmark("ws://b"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	var prefs map[string]json.RawMessage
	if err := json.Unmarshal(data, &prefs); err != nil || len(prefs) != 1 || string(prefs[daemonBookmarksKey]) == "" {
		t.Fatalf("keys %s", data)
	}
	if list, _ := DaemonBookmarks(); !reflect.DeepEqual(list, []string{"ws://a", "ws://b"}) {
		t.Fatal(list)
	}
}

func TestRemoveDaemonBookmark(t *testing.T) {
	dir := bookmarkDir(t)
	path := filepath.Join(dir, "tui.json")
	body := `{"theme":"pi","daemonBookmarks":["ws://a:1","ws://b:2/","ws://b:2/ws","ws://c:3"],` +
		`"daemonAliases":{"local":"Home","ws://a:1/ws":"A","ws://b:2/ws":"B","ws://c:3/ws":"C"}}`
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	// Missing: no write at all.
	if err := RemoveDaemonBookmark("ws://zzz:9"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != body {
		t.Fatalf("missing address rewrote the file: %s", data)
	}
	// Removing one of two addresses of the same endpoint keeps its name.
	if err := RemoveDaemonBookmark("WS://B:2/"); err != nil {
		t.Fatal(err)
	}
	if a, _ := DaemonAliases(); a["ws://b:2/ws"] != "B" {
		t.Fatalf("shared endpoint name cleared: %v", a)
	}
	// Removing the last address of an endpoint removes only its name.
	if err := RemoveDaemonBookmark("ws://a:1"); err != nil {
		t.Fatal(err)
	}
	list, _ := DaemonBookmarks()
	aliases, _ := DaemonAliases()
	if !reflect.DeepEqual(list, []string{"ws://b:2/ws", "ws://c:3"}) {
		t.Fatal(list)
	}
	if !reflect.DeepEqual(aliases, map[string]string{"local": "Home", "ws://b:2/ws": "B", "ws://c:3/ws": "C"}) {
		t.Fatal(aliases)
	}
	data, _ := os.ReadFile(path)
	var prefs map[string]json.RawMessage
	if json.Unmarshal(data, &prefs) != nil || string(prefs["theme"]) != `"pi"` {
		t.Fatalf("other keys lost: %s", data)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
	// No alias key is created when the endpoint was not named.
	if err := os.WriteFile(path, []byte(`{"daemonBookmarks":["ws://x"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveDaemonBookmark("ws://x"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); strings.Contains(string(data), "daemonAliases") {
		t.Fatalf("alias key created: %s", data)
	}
}

func TestRemoveDaemonBookmarkMalformedKept(t *testing.T) {
	dir := bookmarkDir(t)
	path := filepath.Join(dir, "tui.json")
	for _, body := range []string{
		`{"daemonBookmarks":["ws://a"],"daemonAliases":[1]}`,
		`{"daemonBookmarks":"ws://a"}`,
		`{"daemonBookmarks":["ws://a"],`,
	} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if err := RemoveDaemonBookmark("ws://a"); err == nil {
			t.Errorf("%s: removed without error", body)
		}
		if data, _ := os.ReadFile(path); string(data) != body {
			t.Errorf("%s overwritten with %s", body, data)
		}
	}
	if err := RemoveDaemonBookmark("ws://h/?token=secret"); err != errDaemonURL {
		t.Fatal(err)
	}
}
