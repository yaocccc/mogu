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
	CardPrefix          = "card:"
	MeterPrefix         = "meter:"
	legacyMeters        = "plugin-meters"
	QuotaPluginID       = "quota"
	LegacyQuotaPluginID = "planUsage"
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
		if !seen[widget.ID] && (DashboardWidgetName(widget.ID) != "" || IsPluginWidget(widget.ID) || widget.ID == legacyMeters) {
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
// currently unloaded plugins or other daemons. An old aggregate preference
// seeds the individual meters once. It is never a selectable widget.
func (l DashboardLayout) WithPlugins(ids []string) DashboardLayout {
	return l.withPlugins(ids, false)
}

func (l DashboardLayout) withPlugins(ids []string, importingHidden bool) DashboardLayout {
	out := l.Normalized()
	if len(ids) == 0 {
		return out
	}
	// Keep the legacy entry for older daemons. Seed the new meter beside
	// it on first use, unless an explicit new preference already exists.
	const quota = MeterPrefix + QuotaPluginID
	if !importingHidden && slices.Contains(ids, quota) {
		old := slices.IndexFunc(out, func(w DashboardWidget) bool { return w.ID == MeterPrefix+LegacyQuotaPluginID })
		if old >= 0 && !slices.ContainsFunc(out, func(w DashboardWidget) bool { return w.ID == quota }) {
			out = slices.Insert(out, old+1, DashboardWidget{ID: quota, Hidden: out[old].Hidden})
		}
	}
	seen := make(map[string]bool, len(out))
	pos, legacy := len(out), -1
	for i, w := range out {
		seen[w.ID] = true
		switch w.ID {
		case "keyboard-shortcuts":
			pos = i
		case legacyMeters:
			legacy = i
		}
	}
	var meters DashboardLayout
	hasMeter := false
	for _, id := range ids {
		if !IsPluginWidget(id) {
			continue
		}
		meter := strings.HasPrefix(id, MeterPrefix)
		hasMeter = hasMeter || meter
		if seen[id] {
			continue
		}
		seen[id] = true
		if meter {
			meters = append(meters, DashboardWidget{ID: id, Hidden: importingHidden || legacy >= 0 && out[legacy].Hidden})
		} else {
			out = append(out, DashboardWidget{ID: id})
		}
	}
	if importingHidden && legacy >= 0 {
		// Leave the slot for the other meters until registrations arrive.
		return slices.Insert(out, legacy, meters...)
	}
	if hasMeter && legacy >= 0 {
		return slices.Replace(out, legacy, legacy+1, meters...)
	}
	return slices.Insert(out, pos, meters...)
}

// Enabled reports whether a known widget is visible, without allocating a
// normalized copy. Known widgets absent from the layout are enabled.
func (l DashboardLayout) Enabled(id string) bool {
	if DashboardWidgetName(id) == "" && !IsPluginWidget(id) {
		return false
	}
	enabled := true
	for _, widget := range l {
		if widget.ID == id {
			return !widget.Hidden
		}
		if widget.ID == legacyMeters && strings.HasPrefix(id, MeterPrefix) {
			enabled = !widget.Hidden
		}
	}
	if id == MeterPrefix+QuotaPluginID {
		return l.Enabled(MeterPrefix + LegacyQuotaPluginID)
	}
	return enabled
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
	// A saved individual entry takes precedence over legacy hidden IDs.
	var hidden []string
	if a.raw.HiddenPluginMeters.err == nil {
		for _, id := range a.raw.HiddenPluginMeters.value {
			hidden = append(hidden, MeterPrefix+id)
		}
	}
	return layout.withPlugins(hidden, true), welcome
}

func DashboardPrefs() (DashboardLayout, *string) { return ReadPreferences().DashboardPrefs() }

// SaveDashboardPrefs commits both draft preferences in one file replacement.
// A nil welcome keeps the language-dependent default rather than its translation.
func SaveDashboardPrefs(layout DashboardLayout, welcome *string) error {
	return savePrefs(map[string]any{"dashboard": layout.Normalized(), "dashboardWelcome": welcome, "hiddenPluginMeters": nil})
}

// SaveDashboardLayout records the layout in tui.json, preserving every other
// preference. Pass nil to restore the default order with all widgets on.
func SaveDashboardLayout(layout DashboardLayout) error {
	return savePrefs(map[string]any{"dashboard": layout.Normalized(), "hiddenPluginMeters": nil})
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

// SaveDashboardWelcome records the welcome message; "" hides the heading.
func SaveDashboardWelcome(text string) error {
	return savePref("dashboardWelcome", text)
}
