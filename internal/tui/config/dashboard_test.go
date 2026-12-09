package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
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
	if err := os.WriteFile(file, []byte(`{"dashboard":"oops","dashboardWelcome":7,"theme":"dark"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if layout, welcome := DashboardPrefs(); len(layout) != len(defaults) || layout[0] != defaults[0] || welcome != nil {
		t.Fatal(layout, welcome)
	}
	// Unknown and duplicate ids are dropped; missing ones appended enabled.
	if err := os.WriteFile(file, []byte(`{"dashboard":[{"id":"today","hidden":true},{"id":"nope"},{"id":"today"}],"dashboardWelcome":"","custom":{"x":1}}`), 0600); err != nil {
		t.Fatal(err)
	}
	layout, welcome := DashboardPrefs()
	if len(layout) != 9 || layout[0].ID != "today" || !layout[0].Hidden || layout.Enabled("today") || !layout.Enabled("activity") || welcome == nil || *welcome != "" {
		t.Fatal(layout, welcome)
	}
	layout[1].Hidden = true
	if err := SaveDashboardLayout(layout); err != nil {
		t.Fatal(err)
	}
	if err := SaveDashboardWelcome("你好\nworld"); err != nil {
		t.Fatal(err)
	}
	got, welcome := DashboardPrefs()
	if got[1].ID != layout[1].ID || !got[1].Hidden || welcome == nil || *welcome != "你好\nworld" {
		t.Fatal(got, welcome)
	}
	var prefs map[string]json.RawMessage
	data, _ := os.ReadFile(file)
	if json.Unmarshal(data, &prefs) != nil || string(prefs["custom"]) == "" {
		t.Fatalf("other keys lost: %s", data)
	}
}
