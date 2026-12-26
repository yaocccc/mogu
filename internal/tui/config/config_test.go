package config

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func TestKeyChord(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		k    tea.KeyPressMsg
		want string
	}{
		{tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl | tea.ModShift}, "ctrl+shift+p"},
		{tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift}, "shift+enter"},
		{tea.KeyPressMsg{Code: '-', Mod: tea.ModCtrl}, "ctrl+-"},
		{tea.KeyPressMsg{Code: 'L', Text: "L"}, "shift+l"},
		{tea.KeyPressMsg{Code: 'l', Text: "L", Mod: tea.ModShift}, "shift+l"},
		{tea.KeyPressMsg{Code: tea.KeyPgDown}, "pagedown"},
		{tea.KeyPressMsg{Code: tea.KeyEscape}, "escape"},
		{tea.KeyPressMsg{Code: tea.KeyExtended, Text: "ctrl+c"}, ""},
	} {
		if got := KeyChord(tc.k); got != tc.want {
			t.Errorf("%+v: %q != %q", tc.k, got, tc.want)
		}
	}
}

func TestStoreIsolation(t *testing.T) {
	t.Parallel()
	a, b := Store{Dir: t.TempDir()}, Store{Dir: t.TempDir()}
	require.NoError(t, a.SaveLanguage(i18n.Chinese))
	require.NoError(t, b.SaveLanguage(i18n.English))
	require.That(t, a.LoadLanguage() == i18n.Chinese && b.LoadLanguage() == i18n.English)
	require.NoError(t, a.AddVerifiedDaemon("wss://alpha.example/ws", "Alpha", "mogu_dev_storeTestToken0000000001", true))
	require.NoError(t, a.SetDaemonFollowAtStartup("wss://alpha.example/ws", true))
	require.NoError(t, a.UpdateActive("local", map[string]int64{"s1": 10}))
	tokA, err := a.SavedDaemonToken("wss://alpha.example/ws")
	require.NoError(t, err)
	tokB, err := b.SavedDaemonToken("wss://alpha.example/ws")
	require.NoError(t, err)
	require.That(t, tokA == "mogu_dev_storeTestToken0000000001" && tokB == "")
	require.That(t, len(a.ActiveSessions("local")) == 1 && len(b.ActiveSessions("local")) == 0)
	var localA, localB map[string]string
	require.NoError(t, a.SaveRoute(LastRoute, &localA, "local", "r1"))
	require.That(t, a.RouteValues(LastRoute, &localA)["local"] == "r1" && b.RouteValues(LastRoute, &localB)["local"] == "")
}
