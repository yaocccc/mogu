package tui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"
)

// ---- settings (/setting) ----

// openSettings gathers the client's display preferences (theme, sidebar
// position, Dashboard) in one list. The theme and Dashboard entries open the
// same panels as /theme and /dashboard; leaving those with Esc returns here.
// The sidebar entry flips the side in place and saves it.
func (m *Model) openSettings(selected string) tea.Cmd {
	p := m.findPopup("setting")
	if p == nil {
		p = newPopup(kindList, "设置")
		p.tag = "setting"
		p.choose = func(m *Model, o option) tea.Cmd { return m.chooseSetting(p, o.value) }
		m.push(p)
	}
	m.refreshSettings(p, selected)
	return nil
}

func (m *Model) refreshSettings(p *popup, selected string) {
	if selected == "" {
		if o, ok := p.chosen(); ok {
			selected = o.value
		}
	}
	side := "左侧"
	if m.opts.SidebarRight {
		side = "右侧"
	}
	layout := m.opts.Dashboard.Normalized()
	shown := 0
	for _, w := range layout {
		if !w.Hidden {
			shown++
		}
	}
	p.options = []option{
		{value: "theme", label: "主题", detail: m.opts.ThemeName},
		{value: "sidebar", label: "侧栏位置", detail: side},
		{value: "dashboard", label: "Dashboard", detail: fmt.Sprintf("显示 %d/%d 个组件", shown, len(layout))},
	}
	p.selected = 0
	p.selectValue(selected)
	p.help = "Enter 打开/切换 · " + m.keyLabel("tui.select.cancel") + " 关闭"
}

func (m *Model) chooseSetting(p *popup, value string) tea.Cmd {
	back := func(m *Model) tea.Cmd { return m.openSettings(value) }
	switch value {
	case "theme":
		cmd := m.openThemes()
		if t := m.findPopup("theme"); t != nil {
			restore := t.cancel
			t.cancel = func(m *Model) tea.Cmd { return tea.Batch(restore(m), back(m)) }
		}
		return cmd
	case "sidebar":
		next := "right"
		if m.opts.SidebarRight {
			next = "left"
		}
		cmd := m.sidebarCommand(next)
		m.push(p) // choosing popped the list; stay on the same row
		m.refreshSettings(p, value)
		return cmd
	case "dashboard":
		cmd := m.openDashboardSettings("")
		if d := m.findPopup("dashboard"); d != nil {
			d.cancel = back
		}
		return cmd
	}
	return nil
}
