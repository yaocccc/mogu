package tui

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

var pluginWidgetID = regexp.MustCompile(`^[a-z][a-zA-Z0-9_-]{0,31}\.[a-z][a-z0-9_-]{0,31}$`)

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
		valid := w.Kind == "sidebar" && pluginWidgetID.MatchString(w.ID)
		if valid && !seen[key] && m.widgetTitle(w) != "" {
			seen[key] = true
			out = append(out, w)
		}
	}
	return out
}

func (m *Model) widgetVisible(w proto.PluginWidget) bool {
	return !slices.Contains(m.opts.HiddenPluginSidebar, w.ID)
}

func (m *Model) togglePluginWidget(w proto.PluginWidget) error {
	hidden := slices.Clone(m.opts.HiddenPluginSidebar)
	if i := slices.Index(hidden, w.ID); i >= 0 {
		hidden = slices.Delete(hidden, i, i+1)
	} else {
		hidden = append(hidden, w.ID)
	}
	if err := config.SaveHiddenPluginSidebar(hidden); err != nil {
		return err
	}
	m.opts.HiddenPluginSidebar = hidden
	m.side.pluginOffset = 0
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

func (m *Model) pluginWidgetOptions(v proto.PluginInfo) []option {
	var widgets []proto.PluginWidget
	for _, w := range m.pluginWidgets() {
		if owner, _, _ := strings.Cut(w.ID, "."); owner == v.ID {
			widgets = append(widgets, w)
		}
	}
	var options []option
	for _, w := range widgets {
		label := m.tr("Sidebar", "侧栏")
		title := m.widgetTitle(w)
		if len(widgets) > 1 {
			if slices.ContainsFunc(widgets, func(other proto.PluginWidget) bool {
				return other.ID != w.ID && m.widgetTitle(other) == title
			}) {
				label += " · " + w.ID
			}
			label += " · " + title
		}
		options = append(options, option{value: widgetKey(w), data: w, label: label,
			checked: new(m.widgetVisible(w)), hint: title + " · " + line(w.ID)})
	}
	return options
}
