package tui

import (
	"cmp"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// A sidebar card can use the same qualified name as a Dashboard card.
func widgetKey(w proto.PluginWidget) string { return w.Kind + ":" + w.ID }

func (m *Model) widgetTitle(w proto.PluginWidget) string {
	title := line(w.Title)
	return m.tr(title, cmp.Or(line(w.TitleZh), title))
}

func (m *Model) pluginWidgets() []proto.PluginWidget {
	seen := make(map[string]bool)
	var out []proto.PluginWidget
	for _, w := range m.info.PluginWidgets {
		key := widgetKey(w)
		valid := config.IsPluginWidget(key) || w.Kind == "sidebar" && config.IsPluginWidget(config.CardPrefix+w.ID)
		if valid && !seen[key] && m.widgetTitle(w) != "" {
			seen[key] = true
			out = append(out, w)
		}
	}
	return out
}

func (m *Model) dashboardWidgetIDs() []string {
	var ids []string
	for _, w := range m.pluginWidgets() {
		if w.Kind != "sidebar" {
			ids = append(ids, widgetKey(w))
		}
	}
	return ids
}

func (m *Model) widgetVisible(w proto.PluginWidget) bool {
	if w.Kind == "sidebar" {
		return !slices.Contains(m.opts.HiddenPluginSidebar, w.ID)
	}
	return m.opts.Dashboard.Enabled(widgetKey(w))
}

// Reuse the Dashboard preference in both settings pages. Immediate local
// switches must not commit or get overwritten by an unrelated layout draft.
func (m *Model) togglePluginWidget(w proto.PluginWidget, draft *dashboardPage) error {
	if w.Kind == "sidebar" {
		hidden := slices.Clone(m.opts.HiddenPluginSidebar)
		if i := slices.Index(hidden, w.ID); i >= 0 {
			hidden = slices.Delete(hidden, i, i+1)
		} else {
			hidden = append(hidden, w.ID)
		}
		if err := m.stateStore().SaveHiddenPluginSidebar(hidden); err != nil {
			return err
		}
		m.opts.HiddenPluginSidebar = hidden
		m.side.pluginOffset = 0
		return nil
	}
	id := widgetKey(w)
	ids := append(m.dashboardWidgetIDs(), id)
	hidden := m.widgetVisible(w)
	set := func(l config.DashboardLayout) config.DashboardLayout {
		out := l.WithPlugins(ids)
		for i := range out {
			if out[i].ID == id {
				out[i].Hidden = hidden
			}
		}
		return out
	}
	layout := set(m.opts.Dashboard)
	if err := m.stateStore().SaveDashboardLayout(layout); err != nil {
		return err
	}
	m.opts.Dashboard = layout
	if draft != nil {
		draft.layout = set(draft.layout)
	}
	return nil
}

func (m *Model) visibleSidebarCards(cards []view.PluginCard) []view.PluginCard {
	if len(m.opts.HiddenPluginSidebar) == 0 {
		return cards
	}
	return slices.DeleteFunc(slices.Clone(cards), func(c view.PluginCard) bool {
		return slices.Contains(m.opts.HiddenPluginSidebar, c.ID)
	})
}

// Registry changes and Dashboard snapshots travel separately. A cached
// snapshot must not restore a widget after its owner has been unloaded.
func (m *Model) registeredWidget(kind, id string) bool {
	return slices.ContainsFunc(m.info.PluginWidgets, func(w proto.PluginWidget) bool {
		return w.Kind == kind && w.ID == id
	})
}

func (m *Model) dashboardCards(cards []view.PluginCard) []view.PluginCard {
	if len(cards) == 0 {
		return cards
	}
	active := make(map[string]bool, len(cards))
	for _, w := range m.info.PluginWidgets {
		if w.Kind == "card" {
			active[w.ID] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(cards), func(c view.PluginCard) bool { return !active[c.ID] })
}

func (m *Model) visiblePluginMeters(cards []view.PluginMeterCard) []view.PluginMeterCard {
	var out []view.PluginMeterCard
	for _, card := range cards {
		if m.opts.Dashboard.Enabled(config.MeterPrefix+card.ID) && m.registeredWidget("meter", card.ID) {
			out = append(out, card)
		}
	}
	return out
}

func (m *Model) pluginWidgetOptions(v proto.PluginInfo) []option {
	var widgets []proto.PluginWidget
	counts := make(map[string]int)
	for _, w := range m.pluginWidgets() {
		if owner, _, _ := strings.Cut(w.ID, "."); owner == v.ID {
			widgets = append(widgets, w)
			counts[w.Kind]++
		}
	}
	var options []option
	for _, w := range widgets {
		side := w.Kind == "sidebar"
		label := render.Variant(side, m.tr("Sidebar", "侧栏"), m.tr("Dashboard", "首页"))
		title := m.widgetTitle(w)
		if w.Kind == "meter" || counts[w.Kind] > 1 || !side && counts["meter"] != 0 {
			if slices.ContainsFunc(widgets, func(other proto.PluginWidget) bool {
				return (other.Kind == "sidebar") == side && other.ID != w.ID && m.widgetTitle(other) == title
			}) {
				label += " · " + w.ID
			}
			label += " · " + title
		}
		options = append(options, option{value: widgetKey(w), data: w, label: label,
			detail: m.widgetSettingName(w), hint: title + " · " + line(w.ID)})
	}
	return options
}
