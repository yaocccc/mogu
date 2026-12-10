package config

import (
	"encoding/json"
	"os"
)

// Dashboard preferences follow pi-goui internal/core/config/dashboard.go but
// live in the client's tui.json ("dashboard", "dashboardWelcome"), never in
// the agent directory: every client keeps its own layout.

// DashboardWidget identifies a widget and its visibility. Missing Hidden means enabled.
type DashboardWidget struct {
	ID     string `json:"id"`
	Hidden bool   `json:"hidden,omitempty"`
}

// DashboardLayout stores widget preferences in display order. Its zero value
// enables all widgets in the default order.
type DashboardLayout []DashboardWidget

var dashboardDefaults = [...]struct{ id, name string }{
	{"activity", "Activity"},
	{"today", "Today"},
	{"worktree", "Worktree"},
	{"model-usage", "Model Usage"},
	{"token-usage", "Token Usage"},
	{"project-activity", "Project Activity"},
	{"weekly-activity", "Weekly Activity"},
	{"plan-usage", "Plan Usage"},
	{"keyboard-shortcuts", "Shortcuts"},
}

// DashboardWidgetName returns the display name for a known widget, or "".
func DashboardWidgetName(id string) string {
	for _, widget := range dashboardDefaults {
		if widget.id == id {
			return widget.name
		}
	}
	return ""
}

// Normalized returns a fresh, complete layout. The first occurrence of a
// known ID wins; missing widgets are appended enabled in default order.
func (l DashboardLayout) Normalized() DashboardLayout {
	out := make(DashboardLayout, 0, len(dashboardDefaults))
	seen := make(map[string]bool, len(dashboardDefaults))
	for _, widget := range l {
		if DashboardWidgetName(widget.ID) != "" && !seen[widget.ID] {
			out = append(out, widget)
			seen[widget.ID] = true
		}
	}
	for _, widget := range dashboardDefaults {
		if !seen[widget.id] {
			out = append(out, DashboardWidget{ID: widget.id})
		}
	}
	return out
}

// Enabled reports whether a known widget is visible, without allocating a
// normalized copy. Known widgets absent from the layout are enabled.
func (l DashboardLayout) Enabled(id string) bool {
	if DashboardWidgetName(id) == "" {
		return false
	}
	for _, widget := range l {
		if widget.ID == id {
			return !widget.Hidden
		}
	}
	return true
}

// DashboardPrefs reads the layout and the welcome message from tui.json. A
// missing or malformed field means the default (like pi-goui, a bad optional
// field never prevents loading); a nil welcome uses the default text and an
// empty one hides the heading.
func DashboardPrefs() (DashboardLayout, *string) {
	path, err := prefsPath()
	if err != nil {
		return DashboardLayout(nil).Normalized(), nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return DashboardLayout(nil).Normalized(), nil
	}
	var prefs struct {
		Dashboard        json.RawMessage
		DashboardWelcome json.RawMessage
	}
	if json.Unmarshal(data, &prefs) != nil {
		return DashboardLayout(nil).Normalized(), nil
	}
	var layout DashboardLayout
	if len(prefs.Dashboard) != 0 && json.Unmarshal(prefs.Dashboard, &layout) != nil {
		layout = nil
	}
	var welcome *string
	if len(prefs.DashboardWelcome) != 0 {
		// Unmarshalling null into a string would turn the language default
		// into an explicitly blank heading. Decode the optional string itself.
		if json.Unmarshal(prefs.DashboardWelcome, &welcome) != nil {
			welcome = nil
		}
	}
	return layout.Normalized(), welcome
}

// SaveDashboardPrefs commits both draft preferences in one file replacement.
// A nil welcome keeps the language-dependent default rather than its translation.
func SaveDashboardPrefs(layout DashboardLayout, welcome *string) error {
	return savePrefs(map[string]any{"dashboard": layout.Normalized(), "dashboardWelcome": welcome})
}

// SaveDashboardLayout records the layout in tui.json, preserving every other
// preference. Pass nil to restore the default order with all widgets on.
func SaveDashboardLayout(layout DashboardLayout) error {
	return savePref("dashboard", layout.Normalized())
}

// SaveDashboardWelcome records the welcome message; "" hides the heading.
func SaveDashboardWelcome(text string) error {
	return savePref("dashboardWelcome", text)
}
