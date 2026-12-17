package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestDashboardPrefsDefaultsAndRoundTrip(t *testing.T) {
	dir := bookmarkDir(t)
	defaults := DashboardLayout(nil).Normalized()
	if layout, welcome := ReadPreferences().DashboardPrefs(); len(layout) != 8 || layout[0].ID != "activity" || welcome != nil {
		t.Fatal(layout, welcome)
	}
	file := filepath.Join(dir, "tui.json")
	// A malformed optional field falls back to its default only.
	require.NoError(t, os.WriteFile(file, []byte(`{"dashboard":"oops","dashboardWelcome":7,"theme":"dark"}`), 0600))
	if layout, welcome := ReadPreferences().DashboardPrefs(); len(layout) != len(defaults) || layout[0] != defaults[0] || welcome != nil {
		t.Fatal(layout, welcome)
	}
	// Unknown and duplicate ids are dropped; missing ones appended enabled.
	require.NoError(t, os.WriteFile(file, []byte(`{"dashboard":[{"id":"today","hidden":true},{"id":"nope"},{"id":"today"}],"dashboardWelcome":"","custom":{"x":1}}`), 0600))
	layout, welcome := ReadPreferences().DashboardPrefs()
	require.That(t, len(layout) == 8 && layout[0].ID == "today" && layout[0].Hidden && !(layout.Enabled("today")) && layout.Enabled("activity") && welcome != nil && *welcome == "", layout, welcome)
	layout[1].Hidden = true
	require.NoError(t, SaveDashboardLayout(layout))
	require.NoError(t, SaveDashboardPrefs(layout, new("你好\nworld")))
	got, welcome := ReadPreferences().DashboardPrefs()
	require.That(t, got[1].ID == layout[1].ID && got[1].Hidden && welcome != nil && *welcome == "你好\nworld", got, welcome)
	var prefs map[string]json.RawMessage
	data, _ := os.ReadFile(file)
	require.Thatf(t, json.Unmarshal(data, &prefs) == nil && string(prefs["custom"]) != "", "other keys lost: %s", data)
}

func TestDashboardPluginMigrationAndDormantWidgets(t *testing.T) {
	dir := bookmarkDir(t)
	file := filepath.Join(dir, "tui.json")
	old := `{"dashboard":[{"id":"today"},{"id":"plugin-meters","hidden":true},{"id":"activity"},{"id":"card:other.work","hidden":true}],"hiddenPluginMeters":["planUsage","planUsage","bad.id"],"hiddenPluginSidebar":["todo.tasks"],"theme":"pi"}`
	require.NoError(t, os.WriteFile(file, []byte(old), 0600))
	loaded, _ := ReadPreferences().DashboardPrefs()
	require.That(t, !loaded.Enabled("meter:planUsage") && !loaded.Enabled("meter:build") && loaded.Enabled("card:todo.tasks"))
	keys := []string{"meter:build", "meter:planUsage", "card:todo.tasks", "card:todo.tasks", "meter:bad.id", "card:todo.", "card:todo.未验证", "sidebar:todo.tasks"}
	next := loaded.WithPlugins(keys)
	require.That(t, len(next) == 12 && next[0].ID == "today" && next[1].ID == "meter:planUsage" && next[2].ID == "meter:build" && next[3].ID == "activity", next)
	require.That(t, next[1].Hidden && next[2].Hidden && next[4].ID == "card:other.work" && next[4].Hidden && next[len(next)-1].ID == "card:todo.tasks", next)
	// The previous aggregate is gone even when one individual meter is re-enabled.
	next[1].Hidden = false
	require.NoError(t, SaveDashboardPrefs(next, nil))
	again, welcome := ReadPreferences().DashboardPrefs()
	require.That(t, slices.Equal(next, again) && welcome == nil && again.Enabled("meter:planUsage") && !again.Enabled("meter:build") && again.Enabled("meter:new"), again)
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	var prefs map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &prefs))
	require.That(t, prefs["hiddenPluginMeters"] == nil && string(prefs["dashboardWelcome"]) == "null" && string(prefs["theme"]) == `"pi"`, string(data))
	sidebar, err := ReadPreferences().HiddenPluginSidebar()
	require.That(t, err == nil && slices.Equal(sidebar, []string{"todo.tasks"}), sidebar, err)
	require.That(t, slices.Equal(again.WithPlugins(nil).WithPlugins(keys), next))
}

func TestHiddenPluginSidebar(t *testing.T) {
	dir := bookmarkDir(t)
	file := filepath.Join(dir, "tui.json")
	if ids, err := ReadPreferences().HiddenPluginSidebar(); err != nil || len(ids) != 0 {
		t.Fatal(ids, err)
	}
	require.NoError(t, os.WriteFile(file, []byte(`{"theme":"pi","dashboard":[{"id":"today","hidden":true}],"HIDDENPLUGINSIDEBAR":["old"]}`), 0600))
	require.NoError(t, SaveHiddenPluginSidebar([]string{"todo.tasks", "", "todo.tasks", "build.status"}))
	ids, err := ReadPreferences().HiddenPluginSidebar()
	require.That(t, err == nil && len(ids) == 2 && ids[0] == "todo.tasks" && ids[1] == "build.status", ids, err)
	data, _ := os.ReadFile(file)
	var prefs map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &prefs))
	require.That(t, string(prefs["theme"]) == `"pi"` && prefs["dashboard"] != nil && prefs["HIDDENPLUGINSIDEBAR"] == nil, string(data))
	layout, _ := ReadPreferences().DashboardPrefs()
	require.That(t, !(layout.Enabled("today")) && layout.Enabled("meter:planUsage"), layout)
	// A malformed value hides nothing, reports an error and keeps other preferences.
	require.NoError(t, os.WriteFile(file, []byte(`{"linkClick":"copy","hiddenPluginSidebar":"planUsage"}`), 0600))
	a := ReadPreferences()
	ids, err = a.HiddenPluginSidebar()
	link, linkErr := a.LinkClick()
	require.That(t, err != nil && ids == nil && linkErr == nil && link == LinkClickCopy, ids, err, link)
}

func TestQuotaWidgetInheritsLegacyOrderAndVisibilityOnce(t *testing.T) {
	layout := DashboardLayout{{ID: "today"}, {ID: "meter:planUsage", Hidden: true}, {ID: "worktree"}}.Normalized()
	require.That(t, !layout.Enabled("meter:quota"))
	next := layout.WithPlugins([]string{"meter:quota"})
	require.That(t, next[2].ID == "meter:quota" && next[2].Hidden && next[3].ID == "worktree", next)
	next[2].Hidden = false
	again := next.WithPlugins([]string{"meter:quota", "meter:planUsage"})
	require.That(t, again.Enabled("meter:quota") && !again.Enabled("meter:planUsage") && slices.Equal(again, next))
}
