package tui

import (
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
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
	x.home, m.sideFocus = true, true
	g := m.sidebarGroups()[0]
	drain(t, m, m.sidebarProjectDraft(g))
	require.That(t, m.cur == x && !x.home && !m.sideFocus && x.cwd == g.root && x.projectCwd == "" && m.sidebarGroups()[0].expanded)
	require.That(t, x.editor.Value() == "keep [image1]" && x.editor.Area.Column() == 2 && len(x.images) == 1 && x.images[0] == imgA && x.freeDraft())
	calls := methods(d)
	require.That(t, !slices.Contains(calls, proto.MethodSessionNew) && !slices.Contains(calls, proto.MethodSessionOpen), calls)
	x.sending = true
	drain(t, m, m.sidebarProjectDraft(m.sidebarGroups()[1]))
	require.That(t, m.cur != x && m.cur.freeDraft() && m.cur.cwd == "/other" && x.cwd == g.root && x.sending)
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
	if allocs := testing.AllocsPerRun(5, func() { m.pickerBox() }); allocs != 0 {
		t.Errorf("project menu hit testing allocated %.0f times per lookup", allocs)
	}
	// A reordered list must not send an action to the new occupant of the row.
	drain(t, m, event(m, proto.EventProjectsChanged, proto.ProjectsResult{Projects: []proto.Project{b, a}}))
	screen(m)
	box := m.pickerBox()
	require.That(t, box.y == before.y-1, "menu did not follow the rendered project")
	clickAt(t, m, box.x+2, box.y)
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

func TestSidebarProjectManagement(t *testing.T) {
	m, d := modelFixture(t)
	m.projectsKnown = true
	m.projects = []proto.Project{{Name: "One", Cwd: "/a"}, {Name: "Alias", Cwd: "/a/"}}
	projectDaemon(d, m.projects)
	g := m.sidebarGroups()[0]
	g.name = "Alias"
	drain(t, m, m.sidebarProjectActions(g))
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, m.picker == nil && m.form != nil && m.form.rename != nil && *m.form.rename == refOf(m.projects[1]))
	press(t, m, key(tea.KeyEsc))
	drain(t, m, m.addSidebarProject())
	require.That(t, m.form != nil && m.form.rename == nil && !m.form.startup)
}
