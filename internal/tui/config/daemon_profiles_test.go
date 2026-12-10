package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const testToken = "tok-SECRET-123"

func TestValidateDaemonProfile(t *testing.T) {
	dir := bookmarkDir(t)
	if u, err := ValidateDaemonProfile(" WS://Box:7777/ws ", " 构建机 ", testToken); err != nil || u != "ws://box:7777/ws" {
		t.Fatalf("%q %v", u, err)
	}
	if _, err := ValidateDaemonProfile("ws://h", "", testToken); err != nil {
		t.Fatalf("optional name: %v", err)
	}
	for _, tc := range []struct{ url, name, token string }{
		{"http://h", "", testToken},
		{"ws://u:SECRET@h", "", testToken},
		{"ws://h/?token=SECRET", "", testToken},
		{"ws://h/#SECRET", "", testToken},
		{"ws://h/\x1b[2J", "", testToken},
		{"ws://h", "a\u202eb", testToken},
		{"ws://h", "x\x07", testToken},
		{"ws://h", strings.Repeat("n", MaxDaemonAliasRunes+1), testToken},
		{"ws://h", "", ""},
		{"ws://h", "", "   "},
		{"ws://h", "", "tok SECRET"},
		{"ws://h", "", "SECRET\n"},
		{"ws://h", "", "SECRET\x00"},
		{"ws://h", "", "SECRET密"},
		{"ws://h", "", strings.Repeat("S", MaxDaemonTokenBytes+1)},
	} {
		u, err := ValidateDaemonProfile(tc.url, tc.name, tc.token)
		if err == nil {
			t.Errorf("%q %q %q accepted as %q", tc.url, tc.name, tc.token, u)
			continue
		}
		if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("error echoes input: %v", err)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("validation wrote files: %v", entries)
	}
}

func TestAddVerifiedDaemonWithoutRemember(t *testing.T) {
	dir := bookmarkDir(t)
	if err := os.WriteFile(filepath.Join(dir, "tui.json"), []byte(`{"theme":"pi"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := AddVerifiedDaemon("ws://Box:7777", "构建机", testToken, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, daemonTokensFile)); !os.IsNotExist(err) {
		t.Fatalf("token file created without remember: %v", err)
	}
	list, _ := DaemonBookmarks()
	aliases, _ := DaemonAliases()
	if !reflect.DeepEqual(list, []string{"ws://box:7777"}) || aliases["ws://box:7777/ws"] != "构建机" {
		t.Fatalf("%v %v", list, aliases)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "tui.json"))
	if strings.Contains(string(data), "SECRET") || !strings.Contains(string(data), `"theme"`) {
		t.Fatalf("tui.json: %s", data)
	}
	// Adding again neither duplicates the address nor clears the name.
	if err := AddVerifiedDaemon("ws://box:7777", "", testToken, false); err != nil {
		t.Fatal(err)
	}
	list, _ = DaemonBookmarks()
	aliases, _ = DaemonAliases()
	if len(list) != 1 || aliases["ws://box:7777/ws"] != "构建机" {
		t.Fatalf("%v %v", list, aliases)
	}
}

func TestAddVerifiedDaemonRemembersAndForgets(t *testing.T) {
	dir := bookmarkDir(t)
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := AddVerifiedDaemon("ws://a:1", "", testToken, true); err != nil {
		t.Fatal(err)
	}
	if err := AddVerifiedDaemon("wss://b/mogu", "B", "other-token", true); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, daemonTokensFile)
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Perm() != 0o600 || !info.Mode().IsRegular() {
		t.Fatalf("token file %v %v", info, err)
	}
	if d, _ := os.Stat(dir); d.Mode().Perm() != 0o700 {
		t.Fatalf("state dir mode %v", d.Mode())
	}
	// The same endpoint is found from any equivalent address.
	for _, u := range []string{"ws://a:1", "WS://A:1/", "ws://a:1/ws"} {
		if tok, err := SavedDaemonToken(u); err != nil || tok != testToken {
			t.Fatalf("%s: %q %v", u, tok, err)
		}
	}
	if tok, _ := SavedDaemonToken("ws://a:2"); tok != "" {
		t.Fatal("token for another endpoint")
	}
	if _, err := SavedDaemonToken("ws://a:1/?token=x"); err == nil {
		t.Fatal("invalid address accepted")
	}
	tui, _ := os.ReadFile(filepath.Join(dir, "tui.json"))
	if strings.Contains(string(tui), "SECRET") || strings.Contains(string(tui), "other-token") {
		t.Fatalf("token in tui.json: %s", tui)
	}
	// Adding again without remember forgets only this endpoint's token.
	if err := AddVerifiedDaemon("ws://a:1/", "", testToken, false); err != nil {
		t.Fatal(err)
	}
	if tok, _ := SavedDaemonToken("ws://a:1"); tok != "" {
		t.Fatal("token not forgotten")
	}
	if tok, _ := SavedDaemonToken("wss://b/mogu"); tok != "other-token" {
		t.Fatal("other token changed")
	}
	// Forgetting the last token removes the file.
	if err := AddVerifiedDaemon("wss://b/mogu", "", "other-token", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("empty token file kept: %v", err)
	}
}

// A failed tui.json write never leaves a new token behind.
func TestAddVerifiedDaemonRollsBackToken(t *testing.T) {
	dir := bookmarkDir(t)
	if err := AddVerifiedDaemon("ws://old:1", "", "old-token", true); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, daemonTokensFile))
	tuiBefore, _ := os.ReadFile(filepath.Join(dir, "tui.json"))
	commitPrefs = func(map[string]any) error { return errors.New("disk full") }
	t.Cleanup(func() { commitPrefs = savePrefs })
	if err := AddVerifiedDaemon("ws://new:2", "", testToken, true); err == nil {
		t.Fatal("saved without tui.json")
	} else if strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("error echoes token: %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, daemonTokensFile))
	if string(after) != string(before) || strings.Contains(string(after), "SECRET") {
		t.Fatalf("token file changed: %s", after)
	}
	if tuiAfter, _ := os.ReadFile(filepath.Join(dir, "tui.json")); string(tuiAfter) != string(tuiBefore) {
		t.Fatalf("tui.json changed: %s", tuiAfter)
	}
	// Forgetting is rolled back too: the old token stays with its address.
	if err := AddVerifiedDaemon("ws://old:1", "", "old-token", false); err == nil {
		t.Fatal("saved without tui.json")
	}
	if tok, _ := SavedDaemonToken("ws://old:1"); tok != "old-token" {
		t.Fatalf("token lost on failed save: %q", tok)
	}
}

// Malformed tui.json is never overwritten and no token is written.
func TestAddVerifiedDaemonMalformedKept(t *testing.T) {
	dir := bookmarkDir(t)
	tui := filepath.Join(dir, "tui.json")
	for _, body := range []string{`{"theme":`, `{"daemonBookmarks":"ws://h"}`, `{"daemonAliases":[1]}`} {
		if err := os.WriteFile(tui, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if err := AddVerifiedDaemon("ws://h", "n", testToken, true); err == nil {
			t.Errorf("%s: saved", body)
		}
		if data, _ := os.ReadFile(tui); string(data) != body {
			t.Errorf("%s overwritten", body)
		}
		if _, err := os.Lstat(filepath.Join(dir, daemonTokensFile)); !os.IsNotExist(err) {
			t.Errorf("%s: token written", body)
		}
	}
}
