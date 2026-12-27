package tui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
)

const sidebarGroupingTag = "sidebarGrouping"

func (m *Model) openSidebarGrouping() tea.Cmd {
	dismiss, ok := m.dismissModals()
	if !ok {
		return nil
	}
	p := newPopup(kindList, m.tr("Group by", "分组方式"))
	p.tag = sidebarGroupingTag
	grouped := m.opts.SidebarByProject
	p.options = []option{
		{label: m.tr("By status", "按状态"), current: !grouped},
		{label: m.tr("By project", "按项目"), current: grouped, value: "project"},
	}
	if grouped {
		p.selected = 1
	}
	p.choose = func(m *Model, o option) tea.Cmd { return m.setSidebarByProject(o.value == "project") }
	// Like the project ⋯ menu, keep the sidebar focused if it already was.
	focused := m.sideFocus
	m.push(p)
	m.sideFocus = focused
	return dismiss
}

func (m *Model) overlaySidebarGrouping(rows []string, p *popup) {
	labels := make([]string, len(p.options))
	width := projectActionWidth
	for i, o := range p.options {
		labels[i] = o.displayLabel()
		// Reserve the checkmark on either row, without moving the menu.
		width = max(width, ansi.StringWidth(o.label)+4) // "│ " and " ✓"
	}
	b := m.sidebarActionBox(width, len(labels))
	box := make([]string, b.height)
	m.paintCardActions(b, box, cardSelection{moreAction: p.selected}, labels)
	overlayAtWidth(rows, box, b.x, b.y, m.width, b.width)
	m.lay.popup = popupGeom{x: b.x, y: b.y, w: b.width, h: b.height, rows: b.height, screen: true, active: true}
}

func (m *Model) addSidebarProject() tea.Cmd {
	return m.inWorkspace(true, func() tea.Cmd {
		dismiss, ok := m.dismissModals()
		if ok {
			m.openProjectForm(false, nil)
		}
		return dismiss
	})
}

// Resolve again after a workspace switch: the saved list may have reordered.
func (m *Model) sidebarProjectIndex(g sidebarGroup) int {
	if g.root == "" || g.key != m.daemonKey()+"\x00"+g.root {
		return -1
	}
	return m.findProject(proto.ProjectRef{Name: g.name, Cwd: g.root}, true)
}

func (m *Model) sidebarProjectDraft(g sidebarGroup) tea.Cmd {
	return m.inWorkspace(true, func() tea.Cmd {
		i := m.sidebarProjectIndex(g)
		if i < 0 {
			return nil
		}
		ref := refOf(m.projects[i])
		switchCmd := m.switchProject(ref)
		// Switching to the same project normally keeps the chosen worktree.
		t := m.composer()
		reset := m.useDraftTree(t, ref.Cwd)
		var expand tea.Cmd
		if !slices.Contains(m.opts.ExpandedProjects, g.key) {
			expand = m.toggleSidebarGroup(g)
		}
		return tea.Batch(switchCmd, reset, expand, m.activate(t))
	})
}

func (m *Model) sidebarProjectActions(g sidebarGroup) tea.Cmd {
	return m.inWorkspace(true, func() tea.Cmd {
		i := m.sidebarProjectIndex(g)
		if i < 0 || !m.projectsKnown {
			return nil
		}
		// The sidebar already lists the projects. Keep it visible behind
		// the actions, including when it occupies the full screen.
		m.picker = &cardSelection{selected: i, more: i, actionsOnly: true}
		return nil
	})
}

func (m *Model) sidebarActionBox(width, height int) projBox {
	start, inner := m.sideContent()
	width = min(m.width, width)
	row := m.lay.sideMenuRow
	y := row + 1
	if y+height > m.height {
		y = min(row-height, m.height-height)
	}
	return projBox{x: max(0, start+inner-width), y: max(0, y), width: width, height: height, actionsOnly: true}
}
