package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func TestSidebarGrouping(t *testing.T) {
	m, _ := modelFixture(t)
	for _, grouped := range []bool{false, true} {
		drain(t, m, m.openSidebarGrouping())
		p := m.top()
		require.That(t, m.picker == nil && p != nil && len(p.options) == 2 && !p.filter)
		require.That(t, p.options[p.selected].current && !p.options[1-p.selected].current)
		press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
		require.That(t, m.top() == nil && m.opts.SidebarByProject != grouped)
	}
}

func TestSidebarProjectDraft(t *testing.T) {
	m, d := modelFixture(t)
	m.projects = []proto.Project{{Name: "Alias", Cwd: m.opts.Cwd}, {Name: "Other", Cwd: "/other"}}
	projectDaemon(d, m.projects)
	m.opts.SidebarByProject = true
	x := m.cur
	x.setDraftTarget(m.opts.Cwd, "/trees/one")
	x.editor.SetValue("keep [image1]")
	x.editor.Area.SetCursorColumn(2)
	x.images = []view.Image{imgA}
	m.sideFocus = true
	g := m.sidebarGroups()[0]
	drain(t, m, m.sidebarProjectDraft(g))
	require.That(t, m.cur == x && x.unlisted() && !m.sideFocus && x.cwd == g.Root && x.projectCwd == "" && m.sidebarGroups()[0].Expanded)
	require.That(t, x.editor.Value() == "keep [image1]" && x.editor.Area.Column() == 2 && len(x.images) == 1 && x.images[0] == imgA && x.freeDraft())
	calls := methods(d)
	require.That(t, !slices.Contains(calls, proto.MethodSessionNew) && !slices.Contains(calls, proto.MethodSessionOpen), calls)
	x.sending = true
	drain(t, m, m.sidebarProjectDraft(m.sidebarGroups()[1]))
	require.That(t, m.cur != x && m.cur.freeDraft() && m.cur.cwd == "/other" && x.cwd == g.Root && x.sending)
}

func TestSidebarProjectParkedWorkspace(t *testing.T) {
	m, guest := modelFixture(t)
	owner, d := modelFixture(t)
	owner.projects = []proto.Project{{Name: "Owner", Cwd: "/owner"}}
	projectDaemon(d, owner.projects)
	s := owner.parkScope()
	m.workspace, m.parked[s.key] = s, s
	m.startKey, m.startDial = s.key, owner.dial
	x := m.cur
	x.editor.SetValue("guest")
	owner.cur.editor.SetValue("owner")
	drain(t, m, m.sidebarProjectDraft(m.sidebarGroups()[0]))
	require.That(t, m.cur == owner.cur && m.cur.cwd == "/owner" && m.cur.editor.Value() == "owner")
	require.That(t, x.editor.Value() == "guest" && x.cwd == "/project" && !slices.Contains(methods(guest), proto.MethodProjectsUse))
	expect(t, d, proto.MethodProjectsUse, nil)
}

func TestSidebarDirectProjectActions(t *testing.T) {
	m, d := wideFixture(t)
	m.projectsKnown, m.opts.SidebarByProject = true, true
	a := proto.Project{Name: "One", Cwd: "/one"}
	b := proto.Project{Name: "Two", Cwd: "/two", Pinned: true}
	m.projects = []proto.Project{a, b}
	projectDaemon(d, m.projects)
	m.sideFocus, m.choice = true, sideList+2
	screen(m)
	press(t, m, key('m'))
	mustContain(t, m, "取消置顶", "重命名", "删除")
	mustNotContain(t, m, "+ 添加项目", "/two")
	noQueuedRequest(t, d)
	before := m.pickerBox()
	start, inner := m.sideContent()
	require.That(t, before.x == start+inner-4 && before.width == 14 && before.height == 5 && before.framed, before)
	rows := m.pickerRows(before)
	require.That(t, ansi.Strip(strings.Join(rows, "\n")) == "╭────────────╮\n│  取消置顶 │\n│  重命名   │\n│  删除     │\n╰────────────╯", rows)
	th := m.opts.Theme
	require.That(t, strings.Contains(rows[1], render.SidebarHoverRow(bold("  取消置顶 ", th.Accent), 12, th)))
	const deleteColor = "#ef7f88" // classic frame's error tone, also readable on the selected row
	require.That(t, strings.Contains(rows[3], paint("  删除     ", deleteColor)))
	x, y := before.x, before.y
	for _, cell := range [][2]int{{x, y + 1}, {x + 13, y + 2}, {x + 2, y}, {x + 2, y + 4}} {
		require.That(t, m.pointerShapeAt(cell[0], cell[1]) != pointerHand)
		clickAt(t, m, cell[0], cell[1])
		require.That(t, m.picker != nil && m.picker.moreAction == 0)
	}
	require.That(t, m.pointerShapeAt(x+1, y+1) == pointerHand)
	wheelAt(m, x+1, y+1, true)
	require.That(t, m.picker.moreAction == 1)
	press(t, m, key(tea.KeyDown))
	require.That(t, strings.Contains(m.pickerRows(before)[3], render.SidebarHoverRow(bold("  删除     ", deleteColor), 12, th)))
	if allocs := testing.AllocsPerRun(5, func() { m.pickerBox() }); allocs != 0 {
		t.Errorf("project menu hit testing allocated %.0f times per lookup", allocs)
	}
	// A reordered list must not send an action to the new occupant of the row.
	drain(t, m, event(m, proto.EventProjectsChanged, proto.ProjectsResult{Projects: []proto.Project{b, a}}))
	screen(m)
	box := m.pickerBox()
	require.That(t, box.y == before.y-1, "menu did not follow the rendered project")
	clickAt(t, m, box.x+2, box.y+1)
	var pin proto.ProjectPinParams
	expect(t, d, proto.MethodProjectsPin, &pin)
	require.That(t, pin.ProjectRef == refOf(b) && !pin.Pinned && m.picker == nil, pin)

	m.choice = sideList + 2
	press(t, m, key(tea.KeyRight))
	clickAt(t, m, 0, 0)
	require.That(t, !m.hasOverlay(), "outside click exposed the project list")
	press(t, m, key('m'), key(tea.KeyUp), key(tea.KeyEnter))
	mustContain(t, m, "删除项目？", "Two")
	press(t, m, key(tea.KeyEnter)) // cancel by default
	require.That(t, !m.hasOverlay(), "cancel exposed the project list")

	m.sideFocus, m.choice = true, sideList+2
	press(t, m, key('m'))
	drain(t, m, event(m, proto.EventProjectsChanged, proto.ProjectsResult{Projects: []proto.Project{a}}))
	require.That(t, !m.hasOverlay(), "removed project left the menu open")
	noQueuedRequest(t, d)
}

func TestSidebarSubmenuResize(t *testing.T) {
	m, _ := wideFixture(t)
	m.projectsKnown, m.opts.SidebarByProject = true, true
	m.projects = []proto.Project{{Name: "Owner", Cwd: "/work"}}
	_, layout := sideLayout(m)
	start, inner := m.sideContent()
	x, y := start+inner-5, layout.HistoryStart+1
	move(m, x, y)
	clickAt(t, m, x, y)
	require.That(t, m.picker != nil && !m.sideFocus)
	m.update(tea.WindowSizeMsg{Width: 72, Height: 25})
	mustContain(t, m, " Owner", "置顶")
	b := m.pickerBox()
	require.That(t, m.lay.fullSide && b.x+b.width == m.width && b.y == y+1, b)

	// Even with fewer rows than actions, the visible target must match Enter.
	press(t, m, key(tea.KeyUp))
	m.update(tea.WindowSizeMsg{Width: 72, Height: 2})
	mustContain(t, m, "删除")
	b = m.pickerBox()
	require.That(t, b.moreActionAt(0, b.x+1, 1) == 2, b)
}

func TestSidebarSubmenuCompact(t *testing.T) {
	m, _ := wideFixture(t)
	m.projects = []proto.Project{{Pinned: true}}
	m.picker = &cardSelection{actionsOnly: true}
	m.width, m.height, m.lay.sideMenuRow = 10, 8, 7
	b := m.pickerBox()
	require.That(t, b.framed && b.y+b.height == 7 && b.x+b.width <= m.width, b)
	require.That(t, ansi.Strip(m.pickerRows(b)[1]) == "│取消置顶│")
	m.width, m.height = 8, 3
	b = m.pickerBox()
	require.That(t, !b.framed && b.y == 0 && b.height == 3 && b.moreActionAt(0, 0, 2) == 2, b)
	require.That(t, ansi.Strip(m.pickerRows(b)[0]) == "取消置顶")

	m.picker = nil
	drain(t, m, m.openSidebarGrouping())
	rows := []string{"        ", "        ", "        "}
	m.overlaySidebarGrouping(rows, m.top())
	require.That(t, ansi.Strip(rows[1]) == "按状态 ✓" && ansi.Strip(rows[2]) == "按项目  ", rows)
	press(t, m, key(tea.KeyDown))
	m.update(tea.WindowSizeMsg{Width: 72, Height: 1})
	mustContain(t, m, "按项目")
	require.That(t, m.lay.popup.first == 1)
}

func TestSidebarProjectManagement(t *testing.T) {
	m, d := modelFixture(t)
	m.projectsKnown = true
	m.projects = []proto.Project{{Name: "One", Cwd: "/a"}, {Name: "Alias", Cwd: "/a/"}}
	projectDaemon(d, m.projects)
	g := m.sidebarGroups()[0]
	g.Name = "Alias"
	drain(t, m, m.sidebarProjectActions(g))
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, m.picker == nil && m.form != nil && m.form.rename != nil && *m.form.rename == refOf(m.projects[1]))
	press(t, m, key(tea.KeyEsc))
	drain(t, m, m.addSidebarProject())
	require.That(t, m.form != nil && m.form.rename == nil && m.form.path.Value() == m.displayPath(m.opts.Cwd))
}
