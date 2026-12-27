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
	if layout, welcome := ReadPreferences().DashboardPrefs(); len(layout) != 2 || layout[0].ID != "overview" || welcome != nil {
		t.Fatal(layout, welcome)
	}
	file := filepath.Join(dir, "tui.json")
	// A malformed optional field falls back to its default only.
	require.NoError(t, os.WriteFile(file, []byte(`{"dashboard":"oops","dashboardWelcome":7,"theme":"dark"}`), 0600))
	if layout, welcome := ReadPreferences().DashboardPrefs(); len(layout) != len(defaults) || layout[0] != defaults[0] || welcome != nil {
		t.Fatal(layout, welcome)
	}
	// Unknown and duplicate ids are dropped; missing ones appended enabled.
	require.NoError(t, os.WriteFile(file, []byte(`{"dashboard":[{"id":"keyboard-shortcuts","hidden":true},{"id":"activity"},{"id":"project-activity"},{"id":"worktree"},{"id":"nope"},{"id":"token-usage"},{"id":"weekly-activity"},{"id":"model-usage"},{"id":"today"},{"id":"keyboard-shortcuts"}],"dashboardWelcome":"","custom":{"x":1}}`), 0600))
	layout, welcome := ReadPreferences().DashboardPrefs()
	require.That(t, slices.Equal(layout, DashboardLayout{{ID: "keyboard-shortcuts", Hidden: true}, {ID: "overview"}}) && !layout.Enabled("keyboard-shortcuts") && layout.Enabled("overview") && welcome != nil && *welcome == "", layout, welcome)
	layout[1].Hidden = true
	require.NoError(t, SaveDashboardLayout(layout))
	require.NoError(t, SaveDashboardPrefs(layout, new("你好\nworld")))
	got, welcome := ReadPreferences().DashboardPrefs()
	require.That(t, slices.Equal(got, layout) && welcome != nil && *welcome == "你好\nworld", got, welcome)
	var prefs map[string]json.RawMessage
	data, _ := os.ReadFile(file)
	require.Thatf(t, json.Unmarshal(data, &prefs) == nil && string(prefs["custom"]) != "", "other keys lost: %s", data)
}

func TestDashboardPrefsRepeatedFieldReplacesLayout(t *testing.T) {
	file := filepath.Join(bookmarkDir(t), "tui.json")
	data := `{"Dashboard": [{"id":"overview","hidden":true}], "dashboard": [{"id":"overview"}]}`
	require.NoError(t, os.WriteFile(file, []byte(data), 0600))

	got, _ := ReadPreferences().DashboardPrefs()
	want := DashboardLayout{{ID: "overview"}}.Normalized()
	require.Thatf(t, slices.Equal(got, want), "got %+v, want %+v", got, want)

	// Also distinguish replacement from falling back to the default order.
	data = `{"Dashboard":[{"id":"overview","hidden":true}],"dashboard":[{"id":"keyboard-shortcuts"},{"id":"overview","hidden":true}]}`
	require.NoError(t, os.WriteFile(file, []byte(data), 0600))
	got, _ = ReadPreferences().DashboardPrefs()
	want = DashboardLayout{{ID: "keyboard-shortcuts"}, {ID: "overview", Hidden: true}}.Normalized()
	require.Thatf(t, slices.Equal(got, want), "got %+v, want %+v", got, want)
}

func TestDashboardIgnoresLegacyMeterPrefsAndKeepsDormantWidgets(t *testing.T) {
	dir := bookmarkDir(t)
	file := filepath.Join(dir, "tui.json")
	old := `{"dashboard":[{"id":"overview"},{"id":"plugin-meters","hidden":true},{"id":"card:other.work","hidden":true}],"hiddenPluginMeters":["planUsage","planUsage","bad.id"],"hiddenPluginSidebar":["todo.tasks"],"theme":"gradient-classic"}`
	require.NoError(t, os.WriteFile(file, []byte(old), 0600))
	loaded, _ := ReadPreferences().DashboardPrefs()
	require.That(t, len(loaded) == 3 && loaded.Enabled("meter:planUsage") && loaded.Enabled("meter:build") && loaded.Enabled("card:todo.tasks"), loaded)
	require.That(t, DashboardLayout{{ID: "plugin-meters", Hidden: true}}.Enabled("meter:build"))
	keys := []string{"meter:build", "meter:planUsage", "card:todo.tasks", "card:todo.tasks", "meter:bad.id", "card:todo.", "card:todo.未验证", "sidebar:todo.tasks"}
	next := loaded.WithPlugins(keys)
	require.That(t, len(next) == 6 && next[0].ID == "overview" && next[1].ID == "card:other.work" && next[1].Hidden, next)
	require.That(t, next[2].ID == "meter:build" && !next[2].Hidden && next[3].ID == "meter:planUsage" && !next[3].Hidden && next[4].ID == "keyboard-shortcuts" && next[5].ID == "card:todo.tasks", next)
	next[2].Hidden, next[3].Hidden = true, true
	require.NoError(t, SaveDashboardLayout(next))
	saved, _ := ReadPreferences().DashboardPrefs()
	require.That(t, slices.Equal(saved.WithPlugins(nil), next) && !saved.Enabled("meter:build") && !saved.Enabled("meter:planUsage"), saved)
	next[3].Hidden = false
	require.NoError(t, SaveDashboardPrefs(next, nil))
	again, welcome := ReadPreferences().DashboardPrefs()
	require.That(t, slices.Equal(next, again) && welcome == nil && again.Enabled("meter:planUsage") && !again.Enabled("meter:build") && again.Enabled("meter:new"), again)
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	var prefs map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &prefs))
	var hidden []string
	require.NoError(t, json.Unmarshal(prefs["hiddenPluginMeters"], &hidden))
	require.That(t, slices.Equal(hidden, []string{"planUsage", "planUsage", "bad.id"}) && string(prefs["dashboardWelcome"]) == "null" && string(prefs["theme"]) == `"gradient-classic"`, string(data))
	info, err := os.Stat(file)
	require.NoError(t, err)
	require.That(t, info.Mode().Perm() == 0600, info.Mode())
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
	require.NoError(t, os.WriteFile(file, []byte(`{"theme":"gradient-classic","dashboard":[{"id":"overview","hidden":true}],"HIDDENPLUGINSIDEBAR":["old"]}`), 0600))
	require.NoError(t, SaveHiddenPluginSidebar([]string{"todo.tasks", "", "todo.tasks", "build.status"}))
	ids, err := ReadPreferences().HiddenPluginSidebar()
	require.That(t, err == nil && len(ids) == 2 && ids[0] == "todo.tasks" && ids[1] == "build.status", ids, err)
	data, _ := os.ReadFile(file)
	var prefs map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &prefs))
	require.That(t, string(prefs["theme"]) == `"gradient-classic"` && prefs["dashboard"] != nil && prefs["HIDDENPLUGINSIDEBAR"] == nil, string(data))
	layout, _ := ReadPreferences().DashboardPrefs()
	require.That(t, !layout.Enabled("overview") && layout.Enabled("meter:planUsage"), layout)
	// A malformed value hides nothing, reports an error and keeps other preferences.
	require.NoError(t, os.WriteFile(file, []byte(`{"linkClick":"copy","hiddenPluginSidebar":"planUsage"}`), 0600))
	a := ReadPreferences()
	ids, err = a.HiddenPluginSidebar()
	link, linkErr := a.LinkClick()
	require.That(t, err != nil && ids == nil && linkErr == nil && link == LinkClickCopy, ids, err, link)
}

func TestQuotaWidgetIgnoresLegacyOrderAndVisibility(t *testing.T) {
	layout := DashboardLayout{{ID: "overview"}, {ID: "meter:planUsage", Hidden: true}, {ID: "card:user.first"}}.Normalized()
	require.That(t, layout.Enabled("meter:quota"))
	next := layout.WithPlugins([]string{"meter:quota"})
	pos := len(next) - 2
	require.That(t, next[1].ID == "meter:planUsage" && next[2].ID == "card:user.first" && next[pos].ID == "meter:quota" && !next[pos].Hidden && next[pos+1].ID == "keyboard-shortcuts", next)
	next[pos].Hidden = true
	again := next.WithPlugins([]string{"meter:quota", "meter:planUsage"})
	require.That(t, !again.Enabled("meter:quota") && !again.Enabled("meter:planUsage") && slices.Equal(again, next))
	again[pos].Hidden = false
	require.That(t, again.Enabled("meter:quota") && !again.Enabled("meter:planUsage"))
}
