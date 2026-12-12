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
