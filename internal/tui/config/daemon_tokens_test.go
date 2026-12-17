package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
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
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	require.NoError(t, os.Chmod(path, 0o644))
	check("0644")
	if data, _ := os.ReadFile(path); string(data) != body {
		t.Fatal("0644 file overwritten")
	}
	// A symbolic link, even to a private file.
	require.NoError(t, os.Remove(path))
	target := filepath.Join(t.TempDir(), "elsewhere.json")
	require.NoError(t, os.WriteFile(target, []byte(body), 0o600))
	require.NoError(t, os.Symlink(target, path))
	check("symlink")
	if data, _ := os.ReadFile(target); string(data) != body {
		t.Fatal("link target overwritten")
	}
	// Not a regular file.
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Mkdir(path, 0o700))
	check("directory")
	// Malformed content.
	require.NoError(t, os.Remove(path))
	for _, bad := range []string{
		`{"ws://h/ws":`, `{"http://x":"t"}`, `{"ws://h/ws":"bad token"}`, `["t"]`,
		`null`, `{} {}`, `{"ws://h/ws":"fixture"} garbage`, `{"ws://h":"first","ws://h/ws":"second"}`,
		`{"ws://h":"first","ws://h":"second"}`,
	} {
		require.NoError(t, os.WriteFile(path, []byte(bad), 0o600))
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
		require.NoError(t, AddVerifiedDaemon(u, "A", "tok-a", true))
	}
	require.NoError(t, AddVerifiedDaemon("ws://b:2", "", "tok-b", true))
	require.NoError(t, RemoveDaemonBookmark("ws://a:1"))
	if tok, _ := SavedDaemonToken("ws://a:1"); tok != "tok-a" {
		t.Fatal("token removed while another address of the endpoint is saved")
	}
	require.NoError(t, RemoveDaemonBookmark("ws://a:1/ws"))
	if tok, _ := SavedDaemonToken("ws://a:1"); tok != "" {
		t.Fatal("token outlived its last address")
	}
	if tok, _ := SavedDaemonToken("ws://b:2"); tok != "tok-b" {
		t.Fatal("other token removed")
	}
	require.NoError(t, RemoveDaemonBookmark("ws://b:2"))
	if _, err := os.Lstat(filepath.Join(dir, daemonTokensFile)); !os.IsNotExist(err) {
		t.Fatalf("empty token file kept: %v", err)
	}
}
