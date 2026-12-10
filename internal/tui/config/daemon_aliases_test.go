package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDaemonAliasKey(t *testing.T) {
	for in, want := range map[string]string{
		"ws://Box:7777":     "ws://box:7777/ws",
		"ws://box:7777/":    "ws://box:7777/ws",
		"wss://h/mogu":      "wss://h/mogu",
		" WS://[::1]:9/ws ": "ws://[::1]:9/ws",
		"ws://h/?token=s":   "",
		"ws://u:p@h":        "",
		"http://h":          "",
		"":                  "",
	} {
		if got := DaemonAliasKey(in, false); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if DaemonAliasKey("ws://ignored", true) != LocalDaemonAliasKey {
		t.Fatal("local key")
	}
}

func TestDaemonAliasesSetClearAndKeep(t *testing.T) {
	dir := bookmarkDir(t)
	path := filepath.Join(dir, "tui.json")
	if err := os.WriteFile(path, []byte(`{"theme":"pi","daemonBookmarks":["ws://a"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := DaemonAliases(); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	if err := SetDaemonAlias("local", "  本机 cc  "); err != nil {
		t.Fatal(err)
	}
	if err := SetDaemonAlias("WS://Box:7777/", "box"); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"local": "本机 cc", "ws://box:7777/ws": "box"}
	if got, err := DaemonAliases(); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, err)
	}
	if err := SetDaemonAlias("ws://box:7777", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := DaemonAliases(); !reflect.DeepEqual(got, map[string]string{"local": "本机 cc"}) {
		t.Fatal(got)
	}
	data, _ := os.ReadFile(path)
	var prefs map[string]json.RawMessage
	if err := json.Unmarshal(data, &prefs); err != nil || string(prefs["theme"]) != `"pi"` || prefs["daemonBookmarks"] == nil {
		t.Fatalf("other keys lost: %s", data)
	}
	if list, err := DaemonBookmarks(); err != nil || !reflect.DeepEqual(list, []string{"ws://a"}) {
		t.Fatal(list, err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
}

func TestDaemonAliasRejects(t *testing.T) {
	bookmarkDir(t)
	for _, name := range []string{"a\x1b[2J", "evil\u202egnp", "x\u2066y", "zero\u200bwidth", "line\nbreak", strings.Repeat("名", MaxDaemonAliasRunes+1)} {
		if err := SetDaemonAlias("local", name); err == nil {
			t.Errorf("%q accepted", name)
		}
	}
	for _, key := range []string{"", "http://h", "ws://h/?token=secret"} {
		if err := SetDaemonAlias(key, "x"); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("key %q: %v", key, err)
		}
	}
	if got, _ := DaemonAliases(); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestDaemonAliasesMalformedKept(t *testing.T) {
	dir := bookmarkDir(t)
	path := filepath.Join(dir, "tui.json")
	for _, body := range []string{`{`, `{"daemonAliases":["x"]}`, `{"daemonAliases":{"http://h":"x"}}`, `{"daemonAliases":{"local":"a\u001b"}}`} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := DaemonAliases(); err == nil {
			t.Errorf("%s read", body)
		}
		if err := SetDaemonAlias("local", "x"); err == nil {
			t.Errorf("%s overwritten", body)
		}
		if data, _ := os.ReadFile(path); string(data) != body {
			t.Errorf("%s changed to %s", body, data)
		}
	}
}
