package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestDaemonAliasKey(t *testing.T) {
	t.Parallel()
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
	require.That(t, DaemonAliasKey("ws://ignored", true) == LocalDaemonAliasKey, "local key")
}

func TestDaemonAliasesSetClearAndKeep(t *testing.T) {
	dir := bookmarkDir(t)
	path := filepath.Join(dir, "tui.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"theme":"gradient-classic","daemonBookmarks":["ws://a"]}`), 0600))
	if got, err := DaemonAliases(); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	require.NoError(t, SetDaemonAlias("local", "  本机 cc  "))
	require.NoError(t, SetDaemonAlias("WS://Box:7777/", "box"))
	want := map[string]string{"local": "本机 cc", "ws://box:7777/ws": "box"}
	if got, err := DaemonAliases(); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, err)
	}
	require.NoError(t, SetDaemonAlias("ws://box:7777", ""))
	if got, _ := DaemonAliases(); !reflect.DeepEqual(got, map[string]string{"local": "本机 cc"}) {
		t.Fatal(got)
	}
	data, _ := os.ReadFile(path)
	var prefs map[string]json.RawMessage
	if err := json.Unmarshal(data, &prefs); err != nil || string(prefs["theme"]) != `"gradient-classic"` || prefs["daemonBookmarks"] == nil {
		t.Fatalf("other keys lost: %s", data)
	}
	if list, err := ReadPreferences().DaemonBookmarks(); err != nil || !reflect.DeepEqual(list, []string{"ws://a"}) {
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
	got, _ := DaemonAliases()
	require.That(t, len(got) == 0, got)
}

func TestDaemonAliasesMalformedKept(t *testing.T) {
	bodies := []string{`{`, `{"daemonAliases":["x"]}`, `{"daemonAliases":{"http://h":"x"}}`, `{"daemonAliases":{"local":"a\u001b"}}`}
	requireMalformedKept(t, filepath.Join(bookmarkDir(t), "tui.json"), bodies,
		func() error { _, err := DaemonAliases(); return err }, func() error { return SetDaemonAlias("local", "x") })
}
