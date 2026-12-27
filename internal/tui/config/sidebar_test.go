package config

import (
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestSidebarPreferences(t *testing.T) {
	bookmarkDir(t)
	prefs := ReadPreferences()
	grouped, err := prefs.SidebarByProject()
	require.NoError(t, err)
	keys, err := prefs.ExpandedProjects()
	require.NoError(t, err)
	if grouped || keys != nil {
		t.Fatalf("defaults: grouped=%v keys=%q", grouped, keys)
	}

	want := []string{"host\x00/", "host\x00/path with spaces ", " root "}
	require.NoError(t, SaveHiddenPluginSidebar([]string{"plugin.card"}))
	require.NoError(t, SaveSidebarByProject(true))
	require.NoError(t, SaveExpandedProjects(want))
	prefs = ReadPreferences()
	grouped, err = prefs.SidebarByProject()
	require.NoError(t, err)
	keys, err = prefs.ExpandedProjects()
	require.NoError(t, err)
	hidden, err := prefs.HiddenPluginSidebar()
	require.NoError(t, err)
	if !grouped || !slices.Equal(keys, want) || !slices.Equal(hidden, []string{"plugin.card"}) {
		t.Fatalf("round trip: grouped=%v keys=%q hidden=%q", grouped, keys, hidden)
	}
}
