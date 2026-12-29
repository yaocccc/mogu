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
	if t.isChild() {
		back := render.Truncate(m.tr("← Parent  ", "← 主会话  "), w-l.sideToggle.w, "")
		l.parentSession = hitRect{x: -pad + l.sideToggle.w, w: ansi.StringWidth(back)}
		button += paint(back, m.opts.Theme.Accent)
	}
	content := button + m.messageHeader(t, w-ansi.StringWidth(button))
	x := -pad + ansi.StringWidth(button)
	for _, r := range []*hitRect{&l.sessionActions, &l.headerProject, &l.contextStat, &l.gitStat, &l.summaryStat} {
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
	summary := paint("", th.Text)
	if w <= 3 {
		m.lay.summaryStat = hitRect{w: w}
		if w > 1 {
			summary = " " + summary
		}
		return fit(summary, w)
	}
	summary = sep + summary
	w -= ansi.StringWidth(summary)
	context := m.headerContext(t)
	contextWidth := ansi.StringWidth(context)
	if contextWidth > w {
		context, contextWidth = ansi.Cut(context, 0, 1), 1
	}
	// Reserve the menu trigger and two cells between the title and stats.
	menu := !t.unlisted() && t.target().hasActions()
	gap := 2
	if menu {
		gap += 2 // " ›"
	}
	branch := m.branchLabel(t, w-contextWidth-len(sep)-gap-2)
	// Borrow the last separator cell and pad on the right only after
	// budgeting context and Git, so neither loses detail at a breakpoint.
	if w > contextWidth {
		summary += " "
		w--
	}
	m.lay.summaryStat = hitRect{x: w + 1, w: ansi.StringWidth(summary) - 1}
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
	project := m.headerProjectName(t)
	separator, color := " ", dim
	draft := t.draftOnly()
	if draft {
		separator, color = " · ", th.Accent
	}
	showProject := project != "" && ansi.StringWidth(title+separator+project)+gap <= x
	projectHeading := draft && project != "" && (project == title || !showProject)
	if projectHeading {
		title = project
		// Keep a full project name if a single separator cell suffices.
		if ansi.StringWidth(title) == x-gap+1 {
			gap--
		}
	}
	label := render.Truncate(title, x-gap, "…")
	left := paint(label, th.Text)
	if draft {
		left = bold(label, th.Text)
	}
	if projectHeading {
		m.lay.headerProject = hitRect{w: ansi.StringWidth(label)}
	} else if showProject {
		left += paint(separator, dim)
		m.lay.headerProject = hitRect{x: ansi.StringWidth(left), w: ansi.StringWidth(project)}
		left += paint(project, color)
	}
	if menu && x > gap {
		left += paint(" ›", dim)
		m.lay.sessionActions = hitRect{w: ansi.StringWidth(left)}
	}
	return fit(left, x) + context + branch + summary
}

func (m *Model) headerProjectName(t *tab) string {
	root := cmp.Or(m.cardProjectCwd(t), t.cwd, t.snapshot.Meta.Cwd)
	if i := m.projectIndex(); i >= 0 && sameFile(m.projects[i].Cwd, root) && m.projects[i].Name != "" {
		return line(m.projects[i].Name)
	}
	if i := workspaceProject(m.projects, root); i >= 0 {
		p := m.projects[i]
		return line(cmp.Or(p.Name, baseName(p.Cwd)))
	}
	return line(baseName(root))
}

// This overlay never changes the document geometry.
func (m *Model) overlayHeaderProject(rows []string) sidebarTooltip {
	l, s := &m.lay, &m.side
	if !s.pointerKnown || !m.pointerInteractive() || !l.headerProject.contains(s.pointerX-l.mainX, s.pointerY) {
		return sidebarTooltip{}
	}
	cwd := line(cmp.Or(m.cur.cwd, m.cur.snapshot.Meta.Cwd))
	w := min(l.paneW, ansi.StringWidth(cwd)+4)
	if cwd == "" || w < 5 || len(rows) < 4 {
		return sidebarTooltip{}
	}
	body := wrapText(cwd, w-4)
	body = body[:min(len(body), len(rows)-3)]
	box := plainBox(body, w, " ", m.opts.Theme.Border)
	x := min(l.mainX+l.headerProject.x, l.paneX+l.paneW-w)
	overlay(rows, box, x, 1, m.width)
	return sidebarTooltip{x: x, y: 1, width: w, height: len(box)}
}

func (tg target) hasActions() bool {
	return tg.logicalID != "" || tg.file != ""
}

func (m *Model) openSessionActions(t *tab) tea.Cmd {
	tg := t.target()
	if !tg.hasActions() {
		return nil
	}
	p := newPopup(kindList, m.tr("Session actions", "会话操作"))
	p.tag, p.session = "sessionActions", t.session
	if tg.logicalID != "" {
		p.options = append(p.options, option{label: m.tr("Rename", "重命名"), value: "rename"})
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
