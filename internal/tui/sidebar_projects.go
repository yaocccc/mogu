package tui

import (
	"cmp"
	"fmt"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
	"github.com/yaocccc/mogu/internal/tui/sidebar"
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
	width := 0
	for _, o := range p.options {
		width = max(width, ansi.StringWidth(o.label)+2) // reserve " ✓" on either row
	}
	b := m.sidebarActionBox(width, len(p.options), p.selected)
	box := m.sidebarActionRows(b, p.options, p.selected)
	overlayAtWidth(rows, box, b.x, b.y, m.width, b.width)
	m.lay.popup = popupGeom{
		x: b.x, y: b.y, w: b.width, h: b.height, screen: true, active: true,
		first: b.start, rows: b.count, optionY: b.border(), optionLeft: b.border(), optionRight: b.width - b.border(),
	}
}

func (m *Model) addSidebarProject() tea.Cmd {
	return m.inWorkspace(true, func() tea.Cmd {
		dismiss, ok := m.dismissModals()
		if ok {
			m.openProjectForm(nil)
		}
		return dismiss
	})
}

// Resolve again after a workspace switch: the saved list may have reordered.
func (m *Model) sidebarProjectIndex(g sidebar.Group) int {
	if g.Root == "" || !g.BelongsTo(m.daemonKey()) {
		return -1
	}
	return m.findProject(proto.ProjectRef{Name: g.Name, Cwd: g.Root}, true)
}

func (m *Model) sidebarProjectDraft(g sidebar.Group) tea.Cmd {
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
		if !slices.Contains(m.opts.ExpandedProjects, g.Key) {
			expand = m.toggleSidebarGroup(g)
		}
		return tea.Batch(switchCmd, reset, expand, m.activate(t))
	})
}

func (m *Model) sidebarProjectActions(g sidebar.Group) tea.Cmd {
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

func (m *Model) sidebarActionBox(content, count, selected int) projBox {
	start, inner := m.sideContent()
	width := min(m.width, max(14, content+4))
	row := min(m.height, max(-1, m.lay.sideMenuRow))
	// Drop the frame before crowding the labels or covering the anchor.
	framed := width >= content+2 && max(row, m.height-row-1) >= count+2
	b := projBox{width: width, count: min(count, m.height), actionsOnly: true, framed: framed}
	b.start = max(0, selected-b.count+1)
	b.inner = width - 2*b.border()
	b.height = b.count + 2*b.border()
	// Open one cell to the right of the trigger, across the divider if needed.
	b.x = max(0, min(start+inner-m.side.menuInset, m.width-width))
	b.y = row + 1
	if b.y+b.height > m.height {
		b.y = max(0, row-b.height)
	}
	return b
}

func (m *Model) sidebarProjectActionRows(b projBox, labels []string, selected int) []string {
	icons := [...]string{" ", " ", " "}
	var options [len(projectActions)]option
	for i, label := range labels {
		if b.inner >= sidebarProjectLabelWidth+4 { // icon, gap and two insets
			label = icons[i] + label
		}
		options[i].label = label
	}
	// Use the frame's error tone for contrast against the selection background.
	palette, _ := frames.Palette(m.opts.Theme.FramePreset, "error")
	red := palette[0]
	options[2].color = fmt.Sprintf("#%02x%02x%02x", red[0], red[1], red[2])
	return m.sidebarActionRows(b, options[:], selected)
}

func (m *Model) sidebarActionRows(b projBox, options []option, selected int) []string {
	rows := make([]string, b.height)
	th := m.opts.Theme
	pad := " "
	for _, o := range options {
		if ansi.StringWidth(o.label)+render.Variant(o.current, 1, 0)+2 > b.inner {
			pad = ""
			break
		}
	}
	width := b.inner - 2*len(pad)
	for i := range b.count {
		o := options[b.start+i]
		mark := render.Variant(o.current, "✓", "")
		line := pad + fit(o.label, width-ansi.StringWidth(mark)) + mark + pad
		if b.start+i == selected {
			line = render.SidebarHoverRow(bold(line, cmp.Or(o.color, th.Accent)), b.inner, th)
		} else {
			line = paint(line, cmp.Or(o.color, th.Text))
		}
		rows[b.border()+i] = line
	}
	if b.framed {
		return frames.Outline("sidebar", rows, b.width, true, "", th)
	}
	return rows
}
