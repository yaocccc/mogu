package config

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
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
	{"keyboard-shortcuts", "Shortcuts"},
}

// Card IDs are qualified, meter IDs are plugin IDs. Keep both distinct
// from built-ins and from sidebar items with the same qualified name.
const (
	CardPrefix    = "card:"
	MeterPrefix   = "meter:"
	QuotaPluginID = "quota"
)

var pluginWidgetID = regexp.MustCompile(`^(meter:[a-z][a-zA-Z0-9_-]{0,31}|card:[a-z][a-zA-Z0-9_-]{0,31}\.[a-z][a-z0-9_-]{0,31})$`)

func IsPluginWidget(id string) bool { return pluginWidgetID.MatchString(id) }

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
		if !seen[widget.ID] && (DashboardWidgetName(widget.ID) != "" || IsPluginWidget(widget.ID)) {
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

// WithPlugins adds new registrations without dropping saved positions for
// currently unloaded plugins or other daemons.
func (l DashboardLayout) WithPlugins(ids []string) DashboardLayout {
	out := l.Normalized()
	if len(ids) == 0 {
		return out
	}
	seen := make(map[string]bool, len(out))
	pos := len(out)
	for i, w := range out {
		seen[w.ID] = true
		if w.ID == "keyboard-shortcuts" {
			pos = i
		}
	}
	var meters DashboardLayout
	for _, id := range ids {
		if !IsPluginWidget(id) || seen[id] {
			continue
		}
		seen[id] = true
		if strings.HasPrefix(id, MeterPrefix) {
			meters = append(meters, DashboardWidget{ID: id})
		} else {
			out = append(out, DashboardWidget{ID: id})
		}
	}
	return slices.Insert(out, pos, meters...)
}

// Enabled reports whether a known widget is visible, without allocating a
// normalized copy. Known widgets absent from the layout are enabled.
func (l DashboardLayout) Enabled(id string) bool {
	if DashboardWidgetName(id) == "" && !IsPluginWidget(id) {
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
func (a Preferences) DashboardPrefs() (DashboardLayout, *string) {
	layout, err := optional[DashboardLayout](a.raw.Dashboard)
	if err != nil {
		layout = nil
	}
	welcome, err := optional[*string](a.raw.DashboardWelcome)
	if err != nil {
		welcome = nil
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

// HiddenPluginSidebar holds qualified sidebar card IDs for this client.
func (a Preferences) HiddenPluginSidebar() ([]string, error) {
	if err := cmp.Or(a.err, a.raw.HiddenPluginSidebar.err); err != nil {
		return nil, err
	}
	return normalizeIDs(a.raw.HiddenPluginSidebar.value), nil
}

func SaveHiddenPluginSidebar(ids []string) error {
	return savePref("hiddenPluginSidebar", normalizeIDs(ids))
}

func normalizeIDs(ids []string) []string {
	out := []string{}
	for _, id := range ids {
		if id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}
