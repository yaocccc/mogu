package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDashboardPrefsDefaultsAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(proto.EnvStateDir, dir)
	defaults := DashboardLayout(nil).Normalized()
	if layout, welcome := DashboardPrefs(); len(layout) != 9 || layout[0].ID != "activity" || welcome != nil {
		t.Fatal(layout, welcome)
	}
	file := filepath.Join(dir, "tui.json")
	// A malformed optional field falls back to its default only.
	require.NoError(t, os.WriteFile(file, []byte(`{"dashboard":"oops","dashboardWelcome":7,"theme":"dark"}`), 0600))
	if layout, welcome := DashboardPrefs(); len(layout) != len(defaults) || layout[0] != defaults[0] || welcome != nil {
		t.Fatal(layout, welcome)
	}
	// Unknown and duplicate ids are dropped; missing ones appended enabled.
	require.NoError(t, os.WriteFile(file, []byte(`{"dashboard":[{"id":"today","hidden":true},{"id":"nope"},{"id":"today"}],"dashboardWelcome":"","custom":{"x":1}}`), 0600))
	layout, welcome := DashboardPrefs()
	if len(layout) != 9 || layout[0].ID != "today" || !layout[0].Hidden || layout.Enabled("today") || !layout.Enabled("activity") || welcome == nil || *welcome != "" {
		t.Fatal(layout, welcome)
	}
	layout[1].Hidden = true
	require.NoError(t, SaveDashboardLayout(layout))
	require.NoError(t, SaveDashboardWelcome("你好\nworld"))
	got, welcome := DashboardPrefs()
	require.That(t, got[1].ID == layout[1].ID && got[1].Hidden && welcome != nil && *welcome == "你好\nworld", got, welcome)
	var prefs map[string]json.RawMessage
	data, _ := os.ReadFile(file)
	require.Thatf(t, json.Unmarshal(data, &prefs) == nil && string(prefs["custom"]) != "", "other keys lost: %s", data)
}

func TestHiddenPluginMeters(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(proto.EnvStateDir, dir)
	file := filepath.Join(dir, "tui.json")
	if ids, err := ReadPreferences().HiddenPluginMeters(); err != nil || len(ids) != 0 {
		t.Fatal(ids, err)
	}
	require.NoError(t, os.WriteFile(file, []byte(`{"theme":"pi","dashboard":[{"id":"today","hidden":true}],"HIDDENPLUGINMETERS":["old"]}`), 0600))
	require.NoError(t, SaveHiddenPluginMeters([]string{"planUsage", "", "planUsage", "build"}))
	ids, err := ReadPreferences().HiddenPluginMeters()
	require.That(t, err == nil && len(ids) == 2 && ids[0] == "planUsage" && ids[1] == "build", ids, err)
	data, _ := os.ReadFile(file)
	var prefs map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &prefs))
	require.That(t, string(prefs["theme"]) == `"pi"` && prefs["dashboard"] != nil && prefs["HIDDENPLUGINMETERS"] == nil, string(data))
	if layout, _ := DashboardPrefs(); layout.Enabled("today") || !layout.Enabled("plugin-meters") {
		t.Fatal(layout)
	}
	// A malformed value hides nothing, reports an error and keeps other preferences.
	require.NoError(t, os.WriteFile(file, []byte(`{"linkClick":"copy","hiddenPluginMeters":"planUsage"}`), 0600))
	a := ReadPreferences()
	ids, err = a.HiddenPluginMeters()
	link, linkErr := a.LinkClick()
	require.That(t, err != nil && ids == nil && linkErr == nil && link == LinkClickCopy, ids, err, link)
}
