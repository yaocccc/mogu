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

// Draw across the pane, but keep hit boxes and the overlay surface relative
// to the centered column, just like the rest of mainView.
func (m *Model) headerRow(t *tab, column int) string {
	l := &m.lay
	w := max(column, l.paneW)
	pad := l.mainX - l.paneX
	l.sideToggle = hitRect{x: -pad, w: min(3, w)}
	if w == 1 {
		return m.sidebarButton()
	}
	button := fit(" "+m.sidebarButton()+" ", l.sideToggle.w)
	content := m.messageHeader(t, w-l.sideToggle.w)
	x := -pad
	if m.sideLeft() {
		x += l.sideToggle.w
		content = button + content
	} else {
		l.sideToggle.x += w - l.sideToggle.w
		content += button
	}
	for _, r := range []*hitRect{&l.sessionActions, &l.contextStat, &l.gitStat, &l.summaryStat} {
		if r.w > 0 {
			r.x += x
		}
	}
	if w == column {
		return content
	}
	l.paneHeader = content
	l.columnHeader = backdrop(content, pad, pad+column)
	return l.columnHeader
}

// Reserve context and summary first. Git counts only fit as a group.
func (m *Model) messageHeader(t *tab, w int) string {
	if w <= 0 {
		return ""
	}
	th := m.opts.Theme
	const sep = "  "
	summary := ""
	if m.hasSummary() {
		summary = paint("", th.Text)
		if w <= 3 {
			m.lay.summaryStat = hitRect{w: w}
			if w > 1 {
				summary = " " + summary
			}
			return fit(summary, w)
		}
		summary = sep + summary
		w -= ansi.StringWidth(summary)
	}
	context := m.headerContext(t)
	contextWidth := ansi.StringWidth(context)
	if contextWidth > w {
		context, contextWidth = ansi.Cut(context, 0, 1), 1
	}
	// Reserve the menu trigger and two cells between the title and stats.
	menu := !t.unlisted() && !m.showDashboard(t)
	gap := 2
	if menu {
		gap += 2 // " ›"
	}
	branch := m.branchLabel(t, w-contextWidth-len(sep)-gap-2)
	// Borrow the last separator cell and pad on the right only after
	// budgeting context and Git, so neither loses detail at a breakpoint.
	if summary != "" {
		if w > contextWidth {
			summary += " "
			w--
		}
		m.lay.summaryStat = hitRect{x: w + 1, w: ansi.StringWidth(summary) - 1}
	}
	if branch != "" {
		width := ansi.StringWidth(branch)
		w -= width
		m.lay.gitStat = hitRect{x: w, w: width}
		branch = sep + branch
		w -= len(sep)
	}
	x := w - contextWidth
	m.lay.contextStat = hitRect{x: x, w: contextWidth}

	title := line(m.tabName(t))
	dim := cmp.Or(th.Dim, th.Muted)
	left := paint(render.Truncate(title, x-gap, "…"), th.Text)
	if t.draftOnly() {
		if m.showDashboard(t) {
			title = m.tr("Home", "首页")
		}
		project := m.projectTitle(t)
		if ansi.StringWidth(title+" · "+project)+gap <= x {
			left = bold(title, th.Text) + paint(" · ", dim) + paint(project, th.Accent)
		} else {
			if !m.showDashboard(t) {
				title = project
			}
			left = bold(render.Truncate(title, x-gap, "…"), th.Text)
		}
	} else if path := line(m.displayPath(t.cwd)); path != "" && ansi.StringWidth(title)+1+ansi.StringWidth(path)+gap <= x {
		left += " " + paint(path, dim)
	}
	if menu && x > gap {
		left += paint(" ›", dim)
		m.lay.sessionActions = hitRect{w: ansi.StringWidth(left)}
	}
	return fit(left, x) + context + branch + summary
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

func (m *Model) headerContext(t *tab) string {
	th := m.opts.Theme
	dim := cmp.Or(th.Dim, th.Muted)
	percent, label, _ := render.ContextParts(t.meta())
	color := dim
	switch {
	case percent >= 80:
		color = th.Error
	case percent >= 50:
		color = th.Warning
	}
	label = cmp.Or(label, m.tr("Context", "上下文"))
	return paint(" "+label, color)
}
