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

func TestSidebarProjectManagement(t *testing.T) {
	m, d := modelFixture(t)
	m.projectsKnown = true
	m.projects = []proto.Project{{Name: "One", Cwd: "/a"}, {Name: "Alias", Cwd: "/a/"}}
	projectDaemon(d, m.projects)
	g := m.sidebarGroups()[0]
	g.name = "Alias"
	drain(t, m, m.sidebarProjectActions(g))
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, m.form != nil && m.form.rename != nil && *m.form.rename == refOf(m.projects[1]))
	press(t, m, key(tea.KeyEsc))
	drain(t, m, m.addSidebarProject())
	require.That(t, m.form != nil && m.form.rename == nil && !m.form.startup)
}
