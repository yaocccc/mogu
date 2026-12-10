package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Unsafe token files are refused for reading and writing and left as found.
func TestDaemonTokensRefuseUnsafeFiles(t *testing.T) {
	dir := bookmarkDir(t)
	path := filepath.Join(dir, daemonTokensFile)
	body := `{"ws://h/ws":"tok-SECRET"}`
	check := func(name string) {
		t.Helper()
		if _, err := SavedDaemonToken("ws://h"); err == nil {
			t.Errorf("%s: read", name)
		} else if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: error echoes content: %v", name, err)
		}
		if err := AddVerifiedDaemon("ws://h", "", "tok-new", true); err == nil {
			t.Errorf("%s: written", name)
		}
	}
	// Readable by others.
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	check("0644")
	if data, _ := os.ReadFile(path); string(data) != body {
		t.Fatal("0644 file overwritten")
	}
	// A symbolic link, even to a private file.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(target, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	check("symlink")
	if data, _ := os.ReadFile(target); string(data) != body {
		t.Fatal("link target overwritten")
	}
	// Not a regular file.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	check("directory")
	// Malformed content.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{"ws://h/ws":`, `{"http://x":"t"}`, `{"ws://h/ws":"bad token"}`, `["t"]`} {
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		check(bad)
		if data, _ := os.ReadFile(path); string(data) != bad {
			t.Errorf("%s overwritten", bad)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "tui.json")); strings.Contains(string(data), "tok-new") {
		t.Fatalf("token in tui.json: %s", data)
	}
}

// A token is removed with the last saved address of its endpoint.
func TestRemoveDaemonBookmarkForgetsToken(t *testing.T) {
	dir := bookmarkDir(t)
	for _, u := range []string{"ws://a:1", "ws://a:1/ws"} {
		if err := AddVerifiedDaemon(u, "A", "tok-a", true); err != nil {
			t.Fatal(err)
		}
	}
	if err := AddVerifiedDaemon("ws://b:2", "", "tok-b", true); err != nil {
		t.Fatal(err)
	}
	if err := RemoveDaemonBookmark("ws://a:1"); err != nil {
		t.Fatal(err)
	}
	if tok, _ := SavedDaemonToken("ws://a:1"); tok != "tok-a" {
		t.Fatal("token removed while another address of the endpoint is saved")
	}
	if err := RemoveDaemonBookmark("ws://a:1/ws"); err != nil {
		t.Fatal(err)
	}
	if tok, _ := SavedDaemonToken("ws://a:1"); tok != "" {
		t.Fatal("token outlived its last address")
	}
	if tok, _ := SavedDaemonToken("ws://b:2"); tok != "tok-b" {
		t.Fatal("other token removed")
	}
	if err := RemoveDaemonBookmark("ws://b:2"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, daemonTokensFile)); !os.IsNotExist(err) {
		t.Fatalf("empty token file kept: %v", err)
	}
}
