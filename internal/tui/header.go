package tui

import (
	"cmp"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
)

func (m *Model) sidebarButton() string {
	return paint("◫", m.opts.Theme.Text)
}

// Keep the toggle by the divider, borrowing space from the header only
// when the gutter is too narrow. Its hit box is relative to the column.
func (m *Model) headerRow(t *tab, w int) string {
	l := &m.lay
	pad := l.mainX - l.paneX
	if pad >= 3 {
		x := 1 - pad
		if !m.sideLeft() {
			x = l.paneW - pad - 2
		}
		l.sideToggle = hitRect{x: x, w: 1}
		return m.messageHeader(t, w)
	}
	l.sideToggle = hitRect{w: min(3, w)}
	if w == 1 {
		return m.sidebarButton()
	}
	button := fit(" "+m.sidebarButton()+" ", l.sideToggle.w)
	content := m.messageHeader(t, w-l.sideToggle.w)
	if !m.sideLeft() {
		l.sideToggle.x = w - l.sideToggle.w
		return content + button
	}
	l.sessionActions.x += l.sideToggle.w
	l.contextStat.x += l.sideToggle.w
	l.gitStat.x += l.sideToggle.w
	return button + content
}

// messageHeader fits the title and stats into one row. Keep the compact
// context and branch; sacrifice the path, then counts, then title cells.
func (m *Model) messageHeader(t *tab, w int) string {
	if w <= 0 {
		return ""
	}
	th := m.opts.Theme
	title := line(m.tabName(t))
	path := line(m.displayPath(t.cwd))
	context, detail := m.headerContext(t)
	// Reserve the menu trigger and two cells between the title and stats.
	menu := !t.unlisted()
	gap := 2
	if menu {
		gap += 2 // " ›"
	}
	branch := m.branchLabel(t, w-ansi.StringWidth(context)-1-gap-2)
	if branch != "" {
		width := ansi.StringWidth(branch)
		m.lay.gitStat = hitRect{x: w - width, w: width}
		branch = " " + branch
	}
	titleWidth := ansi.StringWidth(title)
	if detail != "" {
		if titleWidth+gap+ansi.StringWidth(context+" "+detail+branch) <= w {
			context += " " + detail
		} else {
			path = ""
		}
	}
	context = render.Truncate(context, w, "…")
	right := context + branch
	x := w - ansi.StringWidth(right)
	m.lay.contextStat = hitRect{x: x, w: ansi.StringWidth(context)}
	dim := cmp.Or(th.Dim, th.Muted)
	left := paint(render.Truncate(title, x-gap, "…"), th.Text)
	if path != "" && titleWidth+1+ansi.StringWidth(path)+gap <= x {
		left += " " + paint(path, dim)
	}
	if menu && x > gap {
		left += paint(" ›", dim)
		m.lay.sessionActions = hitRect{w: ansi.StringWidth(left)}
	}
	return fit(left, x) + right
}

func (m *Model) openSessionActions(t *tab) tea.Cmd {
	tg := t.target()
	p := newPopup(kindList, m.tr("Session actions", "会话操作"))
	p.tag, p.session = "sessionActions", t.session
	if tg.logicalID != "" {
		p.options = append(p.options, option{label: m.tr("Rename", "重命名"), value: "rename"})
	}
	p.options = append(p.options, option{label: m.tr("Close", "关闭"), value: "close"})
	if tg.logicalID != "" {
		p.options = append(p.options, option{label: m.tr("Archive", "归档"), value: "archive"})
	}
	if tg.file != "" || tg.logicalID != "" && (tg.nativeDelete || tg.deleteAll != "") {
		p.options = append(p.options, option{label: m.tr("Delete", "删除"), value: "delete", color: m.opts.Theme.Error})
	}
	p.choose = func(m *Model, o option) tea.Cmd {
		if m.cur != t {
			return nil
		}
		switch o.value {
		case "rename":
			return m.askRename(tg)
		case "close":
			return m.requestClose(t)
		case "archive":
			return m.askArchive(tg)
		case "delete":
			return m.askDelete(tg)
		}
		return nil
	}
	m.push(p)
	return nil
}
