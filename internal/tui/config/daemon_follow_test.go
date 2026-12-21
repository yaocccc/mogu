package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestDaemonFollowAtStartup(t *testing.T) {
	dir := bookmarkDir(t)
	path := filepath.Join(dir, "tui.json")
	check := func(want ...string) {
		t.Helper()
		got, err := ReadPreferences().DaemonFollowAtStartup()
		require.That(t, err == nil && slices.Equal(got, want), got, err)
	}
	check()
	require.NoError(t, os.WriteFile(path, []byte(`{"theme":"gradient-classic","lastDaemon":"local","future":42}`), 0600))
	const a = "wss://build.example/ws"
	const b = "wss://build.example/proxy/ws"
	require.That(t, SetDaemonFollowAtStartup(a, true) != nil, "unsaved address accepted")
	require.NoError(t, AddDaemonBookmark(a))
	require.That(t, SetDaemonFollowAtStartup(a, true) != nil, "missing pairing accepted")
	require.NoError(t, AddVerifiedDaemon("WSS://BUILD.example/", "Build", testToken, true))
	require.NoError(t, AddVerifiedDaemon(b, "Other", testToken, true))
	check() // pairing alone never opts in
	require.NoError(t, SetDaemonFollowAtStartup("WSS://BUILD.example", true))
	require.NoError(t, SetDaemonFollowAtStartup(a, true))
	require.NoError(t, SetDaemonFollowAtStartup(LocalDaemonAliasKey, true))
	require.NoError(t, SetDaemonFollowAtStartup(b, true))
	check(a, "local", b)
	require.NoError(t, SetDaemonAlias(a, "Renamed"))
	require.NoError(t, RemoveDaemonBookmark("wss://build.example/"))
	check(a, "local", b) // equivalent address still saved
	require.NoError(t, RemoveDaemonBookmark(a))
	check("local", b)
	require.NoError(t, AddVerifiedDaemon(a, "", testToken, true))
	check("local", b)
	require.NoError(t, AddVerifiedDaemon(b, "", testToken, false))
	check("local")
	require.NoError(t, SetDaemonFollowAtStartup("local", false))
	check()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.That(t, !strings.Contains(string(data), testToken), "credential in preferences")
	for _, want := range []string{`"lastDaemon": "local"`, `"theme": "gradient-classic"`, `"future": 42`} {
		require.That(t, strings.Contains(string(data), want), "unrelated preference lost", want)
	}
}

func TestDaemonFollowMalformed(t *testing.T) {
	dir := bookmarkDir(t)
	path := filepath.Join(dir, "tui.json")
	for _, data := range []string{
		`{"daemonFollowAtStartup":true}`,
		`{"daemonFollowAtStartup":["local", 1]}`,
		`{"daemonFollowAtStartup":["wss://host/ws?token=SECRET"]}`,
		`{"daemonFollowAtStartup":["wss://user:SECRET@host"]}`,
		`{"daemonFollowAtStartup":["local",""]}`,
	} {
		require.NoError(t, os.WriteFile(path, []byte(data), 0600))
		prefs := ReadPreferences()
		keys, err := prefs.DaemonFollowAtStartup()
		require.That(t, err != nil && !strings.Contains(err.Error(), "SECRET") && len(keys) == 0)
		_, _, err = prefs.Load()
		require.NoError(t, err)
		require.That(t, SetDaemonFollowAtStartup("local", true) != nil)
		after, err := os.ReadFile(path)
		require.That(t, err == nil && string(after) == data, "invalid preferences replaced")
	}
	require.NoError(t, os.WriteFile(path, []byte(`{"DaemonFollowAtStartup":["WSS://A/","wss://a/ws","local","local"]}`), 0600))
	keys, err := ReadPreferences().DaemonFollowAtStartup()
	require.That(t, err == nil && slices.Equal(keys, []string{"wss://a/ws", "local"}), keys)
	require.NoError(t, SetDaemonFollowAtStartup("local", false))
	data, err := os.ReadFile(path)
	require.That(t, err == nil && strings.Count(strings.ToLower(string(data)), "daemonfollowatstartup") == 1)
}
