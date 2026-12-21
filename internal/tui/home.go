package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

func (m *Model) projectTitle(t *tab) string {
	if i := m.projectIndex(); i >= 0 && m.projects[i].Cwd == t.cwd && m.projects[i].Name != "" {
		return line(m.projects[i].Name)
	}
	if i := workspaceProject(m.projects, t.cwd); i >= 0 && m.projects[i].Name != "" {
		return line(m.projects[i].Name)
	}
	if t.cwd != "" {
		return line(baseName(t.cwd))
	}
	return m.tr("New session", "新会话")
}

func (m *Model) navKey(action string) string {
	if m.top() != nil {
		return m.keyLabel(action)
	}
	return strings.Replace(m.keyLabel(action), "^", "Ctrl+", 1)
}

func (m *Model) homeView(t *tab, w, h int) ([]string, *tea.Cursor) {
	rows := make([]string, h)
	if h == 0 {
		return rows, nil
	}
	top, bottom := 0, h-1
	if h >= 3 {
		rows[0] = m.headerRow(t, w)
		top++
		if h >= 24 {
			top++
		}
	}
	if h >= 8 && w >= 8 {
		rows[bottom] = "  " + m.inputFooter(t, w-4, bottom)
		bottom--
	}
	if status := m.workingLine(t); status != "" && bottom > top+1 {
		rows[bottom] = " " + status
		bottom--
	}
	m.lay.bodyTop, m.lay.bodyHeight = top, bottom-top
	m.lay.editorTop = h
	if top < bottom {
		copy(rows[top:bottom], m.dashboardRows(t, w, bottom-top))
	}
	hint := m.tr("Type to start", "输入即新建") + " · " + m.navKey("app.session.resume") + m.tr(" Resume · / Commands", " 恢复 · / 命令")
	if w < 38 {
		hint = m.tr("Type", "输入") + " · " + m.navKey("app.session.resume") + " · /"
	}
	rows[bottom] = paint(clip("  "+hint, w), m.opts.Theme.Muted)
	rows = fitRows(rows, w, h)
	m.overlaySummary(rows, w)
	m.overlayFooter(t, rows, w)
	if p := m.top(); p != nil {
		return m.placePopup(rows, p, w, h, h)
	}
	return rows, nil
}
