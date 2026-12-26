package tui

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// projectDaemon keeps a project list like the daemon would.
func projectDaemon(d *fakeDaemon, projects []proto.Project) *[]proto.Project {
	list := &projects
	reply := func() (any, *proto.Error) {
		return proto.ProjectsResult{Projects: append([]proto.Project(nil), *list...)}, nil
	}
	d.on(proto.MethodProjectsList, func(proto.Frame) (any, *proto.Error) { return reply() })
	d.on(proto.MethodProjectsUse, func(proto.Frame) (any, *proto.Error) { return reply() })
	d.on(proto.MethodProjectsAdd, func(f proto.Frame) (any, *proto.Error) {
		var p proto.ProjectAddParams
		_ = json.Unmarshal(f.Params, &p)
		*list = append(*list, proto.Project{Name: p.Name, Cwd: p.Cwd})
		return reply()
	})
	d.on(proto.MethodProjectsRename, func(f proto.Frame) (any, *proto.Error) {
		var p proto.ProjectRenameParams
		_ = json.Unmarshal(f.Params, &p)
		for i := range *list {
			if (*list)[i].Name == p.Name && (*list)[i].Cwd == p.Cwd {
				(*list)[i].Name = p.NewName
			}
		}
		return reply()
	})
	d.on(proto.MethodProjectsPin, func(f proto.Frame) (any, *proto.Error) {
		var p proto.ProjectPinParams
		_ = json.Unmarshal(f.Params, &p)
		for i := range *list {
			if (*list)[i].Name == p.Name {
				(*list)[i].Pinned = p.Pinned
			}
		}
		return reply()
	})
	d.on(proto.MethodProjectsDelete, func(f proto.Frame) (any, *proto.Error) {
		var p proto.ProjectRef
		_ = json.Unmarshal(f.Params, &p)
		out := (*list)[:0]
		for _, x := range *list {
			if x.Name != p.Name {
				out = append(out, x)
			}
		}
		*list = out
		return reply()
	})
	return list
}

func mustProjectHeading(t *testing.T, m *Model, name string) {
	t.Helper()
	first, _, _ := strings.Cut(screen(m), "\n")
	start, w := m.sideContent()
	row := ansi.Cut(first, start, start+w)
	require.Thatf(t, strings.HasPrefix(row, name+" ") && strings.HasSuffix(row, " ⌄"), "expected project selector for %q, got %q", name, row)
}

func clickProjectFormButton(t *testing.T, m *Model, label string) {
	t.Helper()
	rows := strings.Split(screen(m), "\n")
	b := m.formBox()
	y := b.y + b.height - 1 - b.border()
	before, _, found := strings.Cut(ansi.Cut(rows[y], b.x, b.x+b.width), label)
	require.Thatf(t, found, "button %q not visible on row %d: %q", label, y, rows[y])
	clickAt(t, m, b.x+ansi.StringWidth(before), y)
}

func TestProjectDropdownSwitchAddAndManage(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	projectDaemon(d, []proto.Project{{Name: "alpha", Cwd: "/home/u/alpha", LastUsed: 2}, {Name: "project", Cwd: "/project", LastUsed: 1}})
	d.on(proto.MethodFSDirs, func(f proto.Frame) (any, *proto.Error) {
		return proto.FSDirsResult{Dir: "/srv", Entries: []string{".hidden", "beta", "bin"}}, nil
	})
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	expect(t, d, proto.MethodProjectsList, nil)
	// The launch directory's project is selected; the header shows its name
	// and the number of projects.
	require.Thatf(t, m.selected.Name == "project" && m.form == nil, "launch project not selected: %+v", m.selected)
	mustProjectHeading(t, m, "project")
	mustContain(t, m, "2 ⌄")
	// /project opens the dropdown under the sidebar header, not centred.
	typeText(t, m, "/project")
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodProjectsList, nil)
	b := m.pickerBox()
	require.Thatf(t, m.picker != nil && b.x >= 0 && b.x+b.width <= m.lay.sideW, "dropdown not in the sidebar: %+v", b)
	mustContain(t, m, "alpha", "~/alpha", "+ 添加项目…")
	// Switch: RECENTS, branch and drafts follow; the project becomes recent.
	press(t, m, key(tea.KeyUp), key(tea.KeyEnter))
	var use proto.ProjectRef
	expect(t, d, proto.MethodProjectsUse, &use)
	var list proto.SessionsListParams
	expect(t, d, proto.MethodSessionsList, &list)
	require.That(t, use.Name == "alpha" && m.opts.Cwd == "/home/u/alpha" && list.ProjectCwd == "/home/u/alpha" && list.Cwd == "" && m.cur.cwd == "/home/u/alpha" && m.picker == nil, use, m.opts.Cwd, list)
	mustProjectHeading(t, m, "alpha")
	// Add Project: Name + Path with fs.dirs completion (hidden folders skipped).
	drain(t, m, m.openProjectPicker())
	press(t, m, key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, m.form != nil && m.picker == nil, "add form not opened")
	v := m.View()
	fb := m.formBox()
	x, y := m.lay.mainX+(m.lay.mainW-fb.width)/2, m.lay.bodyTop+(m.lay.bodyHeight-fb.height)/2
	require.Thatf(t, fb.x == x && fb.y == y, "add form not centred in main area: %+v, want origin (%d,%d)", fb, x, y)
	require.Thatf(t, v.Cursor != nil && v.Cursor.X == fb.x+4 && v.Cursor.Y == fb.y+2, "cursor not at start of centred name field: %+v in %+v", v.Cursor, fb)
	typeText(t, m, "beta")
	press(t, m, key(tea.KeyTab), key('u', tea.ModCtrl))
	typeText(t, m, "/srv/b")
	var q proto.FSDirsParams
	expect(t, d, proto.MethodFSDirs, &q)
	mustContain(t, m, "tab /srv/beta/")
	press(t, m, key(tea.KeyTab))
	if v := m.form.path.Value(); v != "/srv/beta/" {
		t.Fatal(v)
	}
	clickProjectFormButton(t, m, "+ 添加")
	var add proto.ProjectAddParams
	expect(t, d, proto.MethodProjectsAdd, &add)
	require.That(t, add.Name == "beta" && add.Cwd == "/srv/beta" && m.form == nil && m.opts.Cwd == "/srv/beta" && m.selected.Name == "beta", add, m.opts.Cwd, m.selected)
	// The ⋯ menu: pin, rename, delete (delete asks, defaulting to 取消).
	drain(t, m, m.openProjectPicker())
	m.picker.selected = 2
	press(t, m, key(tea.KeyRight))
	mustContain(t, m, "置顶", "重命名", "删除")
	press(t, m, key(tea.KeyEnter))
	var pin proto.ProjectPinParams
	expect(t, d, proto.MethodProjectsPin, &pin)
	require.That(t, pin.Pinned && pin.Name == "beta", pin)
	m.picker.selected = 2
	press(t, m, key(tea.KeyRight), key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, m.form != nil && m.form.rename != nil, "rename form not opened")
	if b := m.formBox(); b.x < 0 || b.x+b.width > m.lay.sideW {
		t.Fatalf("rename form not in the sidebar: %+v", b)
	}
	press(t, m, key('u', tea.ModCtrl))
	typeText(t, m, "gamma")
	press(t, m, key(tea.KeyEnter))
	var rn proto.ProjectRenameParams
	expect(t, d, proto.MethodProjectsRename, &rn)
	require.That(t, rn.Name == "beta" && rn.NewName == "gamma" && m.selected.Name == "gamma", rn, m.selected)
	m.picker.selected = 2
	press(t, m, key(tea.KeyRight), key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyEnter))
	mustContain(t, m, "删除项目？", "不会删除目录或会话")
	press(t, m, key(tea.KeyEnter)) // default 取消
	noQueuedRequest(t, d)
	m.picker.selected = 2
	press(t, m, key(tea.KeyRight), key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyEnter), key('y'))
	var del proto.ProjectRef
	expect(t, d, proto.MethodProjectsDelete, &del)
	// Deleting the selected project falls back to the launch directory's.
	require.That(t, del.Name == "gamma" && m.selected.Name == "project" && m.opts.Cwd == "/project", del, m.selected)
	// Another client's change replaces the list.
	drain(t, m, event(m, proto.EventProjectsChanged, proto.ProjectsResult{Projects: []proto.Project{{Name: "project", Cwd: "/project"}, {Name: "zeta", Cwd: "/z"}}}))
	require.That(t, len(m.projects) == 2 && m.projects[1].Name == "zeta", m.projects)
	// Clicking outside the dropdown closes it.
	drain(t, m, m.openProjectPicker())
	drain(t, m, m.update(tea.MouseClickMsg{X: m.lay.mainX + 40, Y: 5, Button: tea.MouseLeft}))
	require.That(t, m.picker == nil, "outside click kept the dropdown")
}

func TestStartupAsksToNameTheProject(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	projectDaemon(d, []proto.Project{{Name: "elsewhere", Cwd: "/elsewhere", LastUsed: 3}})
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	expect(t, d, proto.MethodProjectsList, nil)
	require.That(t, m.form != nil && m.form.startup && m.form.name.Value() == "project", "no setup form for an unknown launch directory")
	mustContain(t, m, "设置项目", "此目录还没有项目。", "⏎ / esc 创建项目")
	press(t, m, key(tea.KeyEscape)) // Esc creates the project too.
	var add proto.ProjectAddParams
	expect(t, d, proto.MethodProjectsAdd, &add)
	require.That(t, add.Name == "project" && add.Cwd == "/project" && m.selected.Cwd == "/project" && m.form == nil, add, m.selected)
}

func TestProjectListUnavailable(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	d.on(proto.MethodProjectsList, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnavailable, Message: "project list unavailable"}
	})
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	require.That(t, !m.projectsKnown && m.form == nil && m.toast.level != levelError, "failed to settle startup after project list error")
	mustProjectHeading(t, m, "project")
	mustContain(t, m, "/project")
	drain(t, m, m.openProjectPicker())
	require.That(t, m.picker == nil && strings.Contains(m.toast.text, "项目列表暂不可用"), "dropdown opened without a project list")
}

func TestProjectDropdownAddCentresBesideInspector(t *testing.T) {
	t.Parallel()
	m, _ := inspectorFixture(t, 160, 40, writeTool())
	clickInspectTarget(t, m, false)
	m.openProjectForm(false, nil)
	screen(m)
	require.That(t, m.lay.sideW > 0 && m.lay.detailW > 0, "expected sidebar and inspector")
	b := m.formBox()
	require.Thatf(t, b.x == m.lay.mainX+(m.lay.mainW-b.width)/2, "add form not centred beside inspector: %+v, main=%d+%d", b, m.lay.mainX, m.lay.mainW)
}

func TestProjectDropdownFitsSmallScreens(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	projectDaemon(d, []proto.Project{{Name: "alpha", Cwd: "/a"}, {Name: "project", Cwd: "/project"}})
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	for _, s := range [][2]int{{40, 12}, {80, 24}, {140, 40}, {20, 7}} {
		m.picker, m.form = nil, nil
		drain(t, m, m.openProjectPicker())
		checkGeometry(t, m, s[0], s[1])
		m.picker.more = 0
		checkGeometry(t, m, s[0], s[1])
		m.picker = nil
		m.openProjectForm(false, nil)
		checkGeometry(t, m, s[0], s[1])
		mustContain(t, m, "+ 添加  关闭")
		clickProjectFormButton(t, m, "关闭")
		require.That(t, m.form == nil, "close button did not dismiss the add form")
		m.openProjectForm(true, nil)
		checkGeometry(t, m, s[0], s[1])
	}
	_ = tea.Quit
}

// methods drains the requests the daemon has seen so far.
func methods(d *fakeDaemon) []string {
	frames := queued(d)
	out := make([]string, 0, len(frames))
	for _, f := range frames {
		out = append(out, f.Method)
	}
	return out
}

func TestWorkspaceProjectMatching(t *testing.T) {
	t.Parallel()
	projects := []proto.Project{
		{Name: "root", Cwd: "/", LastUsed: 9},
		{Name: "app", Cwd: "/srv/app/", LastUsed: 1},
		{Name: "apple", Cwd: "/srv/apple", LastUsed: 5},
		{Name: "app-new", Cwd: "/srv/app", LastUsed: 4},
		{Name: "app-tie", Cwd: "/srv/app", LastUsed: 4},
		{Name: "pkg", Cwd: "/srv/app/pkg", LastUsed: 2},
		{Name: "relative", Cwd: "srv/app", LastUsed: 99},
		{Name: "blank", LastUsed: 99},
	}
	name := func(i int) string {
		if i < 0 {
			return ""
		}
		return projects[i].Name
	}
	for dir, want := range map[string]string{
		"/srv/app":            "app-new", // same directory: most recent, a tie keeps list order
		"/srv/app/pkg/x/../y": "pkg",     // deepest ancestor, after cleaning
		"/srv/app/cmd":        "app-new",
		"/srv/apple/x":        "apple", // whole components: not app
		"/srv/applesauce":     "root",  // only the root contains it
		"/":                   "root",
		"srv/app/x":           "relative",
		"":                    "",
	} {
		if got := name(workspaceProject(projects, dir)); got != want {
			t.Errorf("%q: got %q, want %q", dir, got, want)
		}
	}
	if got := name(workspaceProject(projects[1:6], "/home/u")); got != "" {
		t.Errorf("no ancestor: got %q", got)
	}
	// The local hint wins over the launch directory; then the most recent.
	if i, local := preferredProject(projects[1:6], "/srv/apple/a", "/srv/app"); !local || name(i+1) != "apple" {
		t.Fatal(name(i+1), local)
	}
	if i, local := preferredProject(projects[1:6], "/elsewhere", "/nowhere"); local || name(i+1) != "apple" {
		t.Fatal(name(i+1), local)
	}
}

// Starting in a project's subdirectory selects it for this client only.
func TestStartupSelectsWorkspaceProjectWithoutUse(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	m.launchCwd, m.opts.Cwd, m.cur.cwd = "/srv/app/pkg", "/srv/app/pkg", "/srv/app/pkg"
	projectDaemon(d, []proto.Project{{Name: "other", Cwd: "/other", LastUsed: 9}, {Name: "srv", Cwd: "/srv", LastUsed: 8}, {Name: "app", Cwd: "/srv/app", LastUsed: 1}})
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	require.Thatf(t, m.selected.Name == "app" && m.opts.Cwd == "/srv/app" && m.cur.cwd == "/srv/app" && m.form == nil, "selected %+v cwd %s", m.selected, m.opts.Cwd)
	got := methods(d)
	require.Thatf(t, !slices.Contains(got, proto.MethodProjectsUse), "startup told other clients: %v", got)
	mustProjectHeading(t, m, "app")
	// Another client using a project reorders the list; this client keeps
	// its own selection and says nothing.
	drain(t, m, event(m, proto.EventProjectsChanged, proto.ProjectsResult{Projects: []proto.Project{{Name: "other", Cwd: "/other", LastUsed: 10}, {Name: "app", Cwd: "/srv/app", LastUsed: 1}, {Name: "srv", Cwd: "/srv", LastUsed: 8}}}))
	require.That(t, m.selected.Name == "app" && m.opts.Cwd == "/srv/app", m.selected)
	noQueuedRequest(t, d)
}

// With a daemon address, the client's own directory is tried first, then
// the daemon's default directory; an unknown local path is never offered.
func TestStartupWithAddressPrefersLocalWorkspace(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ local, want, cwd string }{
		{"/home/u/work/x", "work", "/home/u/work"},
		{"/home/u/elsewhere", "project", "/project"},
	} {
		m, d := wideFixture(t)
		m.localCwd = tc.local // m.launchCwd is the daemon default, /project
		projectDaemon(d, []proto.Project{{Name: "project", Cwd: "/project", LastUsed: 5}, {Name: "work", Cwd: "/home/u/work", LastUsed: 1}})
		drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
		require.Thatf(t, m.selected.Name == tc.want && m.opts.Cwd == tc.cwd && !slices.Contains(methods(d), proto.MethodProjectsUse), "%s: selected %+v cwd %s", tc.local, m.selected, m.opts.Cwd)
	}
	m, d := wideFixture(t)
	m.localCwd = "/home/u/laptop-only"
	projectDaemon(d, []proto.Project{{Name: "work", Cwd: "/home/u/work"}})
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	require.That(t, m.form != nil && m.form.startup && m.form.path.Value() == "/project" && m.form.name.Value() == "project", "the setup form must offer the daemon's directory, not the local one")
}

// --continue waits for the first project list: the project may move.
func TestContinueWaitsForTheWorkspaceProject(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ launch, want string }{{"/project", "workspace"}, {"/project/sub", "workspace"}} {
		m, d := wideFixture(t)
		m.opts.Continue = true
		m.launchCwd, m.opts.Cwd, m.cur.cwd = tc.launch, tc.launch, tc.launch
		d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
			var p proto.SessionsListParams
			_ = json.Unmarshal(f.Params, &p)
			id := "subdirectory"
			if p.Cwd == "/project" {
				id = "workspace"
			}
			return proto.SessionsListResult{Total: 1, Sessions: []proto.SessionSummary{{LogicalID: id, File: p.Cwd + "/a.jsonl", Cwd: p.Cwd, Name: "a"}}}, nil
		})
		drain(t, m, m.history())
		require.That(t, m.startup && m.cur.file == "" && !slices.Contains(methods(d), proto.MethodSessionOpen), "opened a session before the project was known")
		projectDaemon(d, []proto.Project{{Name: "project", Cwd: "/project"}})
		drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
		var open proto.SessionOpenParams
		expect(t, d, proto.MethodSessionOpen, &open)
		require.Thatf(t, !m.startup && open.LogicalID == tc.want && open.File == "", "%s: opened %+v", tc.launch, open)
	}
}

// A reordered or edited list keeps the dropdown on the same rows.
func TestProjectPickerKeepsRowsAcrossReorder(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	list := projectDaemon(d, []proto.Project{{Name: "project", Cwd: "/project", LastUsed: 3}, {Name: "beta", Cwd: "/b", LastUsed: 2}, {Name: "gamma", Cwd: "/g", LastUsed: 1}})
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	drain(t, m, m.openProjectPicker())
	m.picker.selected, m.picker.more = 1, 2 // beta highlighted, gamma's ⋯ open
	reorder := func(p ...proto.Project) {
		drain(t, m, event(m, proto.EventProjectsChanged, proto.ProjectsResult{Projects: p}))
	}
	reorder(proto.Project{Name: "gamma", Cwd: "/g"}, proto.Project{Name: "beta", Cwd: "/b"}, proto.Project{Name: "project", Cwd: "/project"})
	require.Thatf(t, m.picker.selected == 1 && m.picker.more == 0, "rows moved: %+v", *m.picker)
	reorder(proto.Project{Name: "beta", Cwd: "/b"}, proto.Project{Name: "gamma", Cwd: "/g"}, proto.Project{Name: "project", Cwd: "/project"})
	require.Thatf(t, m.picker.selected == 0 && m.picker.more == 1, "rows moved: %+v", *m.picker)
	// The ⋯ action acts on gamma, wherever it now is.
	*list = m.projects
	press(t, m, key(tea.KeyEnter))
	var pin proto.ProjectPinParams
	expect(t, d, proto.MethodProjectsPin, &pin)
	require.That(t, pin.Name == "gamma" && pin.Pinned, pin)
	// The Add row stays the Add row; a deleted highlight falls back in range.
	m.picker.selected = len(m.projects)
	reorder(proto.Project{Name: "project", Cwd: "/project"}, proto.Project{Name: "gamma", Cwd: "/g"})
	require.That(t, m.picker.selected == 2, m.picker.selected)
	m.picker.selected = 1
	reorder(proto.Project{Name: "project", Cwd: "/project"})
	require.Thatf(t, m.picker.selected == 1 && m.picker.more == -1, "%+v", *m.picker)
	// Many projects: the highlight stays inside the visible window.
	var many []proto.Project
	for i := range 20 {
		many = append(many, proto.Project{Name: fmt.Sprintf("p%02d", i), Cwd: fmt.Sprintf("/p/%02d", i)})
	}
	reorder(many...)
	m.picker.selected = 15
	reorder(append([]proto.Project{many[15]}, append(many[:15:15], many[16:]...)...)...)
	if b := m.pickerBox(); m.picker.selected != 0 || b.start != 0 {
		t.Fatalf("%d %+v", m.picker.selected, b)
	}
	reorder(append(append(many[:15:15], many[16:]...), many[15])...)
	if b := m.pickerBox(); m.picker.selected != 19 || 19 < b.start || 19 >= b.start+b.count {
		t.Fatalf("%d %+v", m.picker.selected, b)
	}
}

func TestProjectFormNoSoftLockOnDisconnectAndBusy(t *testing.T) {
	t.Parallel()
	// Submitting while disconnected must warn without setting busy or locking the form.
	m, _ := wideFixture(t)
	m.conn = nil
	m.openProjectForm(false, nil)
	m.form.name.SetValue("offline-proj")
	m.form.path.SetValue("/offline")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.form != nil && !m.form.busy, "disconnected submit soft-locked project form")
	press(t, m, key(tea.KeyEscape))
	require.That(t, m.form == nil, "disconnected form did not close on Esc")

	// While busy, clicks and duplicate submits are ignored, dropConnection clears busy,
	// and double Ctrl+C still lets the user quit.
	m, d := wideFixture(t)
	m.openProjectForm(false, nil)
	m.form.name.SetValue("busy-proj")
	m.form.path.SetValue("/busy")
	b := m.formBox()
	add, _ := m.formLabels()
	actionY := b.y + b.border() + b.actionRow(m.form)
	closeX := b.fieldX() + ansi.StringWidth(add) + 2

	cmd := m.update(key(tea.KeyEnter))
	require.That(t, cmd != nil && m.form != nil && m.form.busy, "connected submit did not enter busy state")
	require.That(t, m.pointerShapeAt(closeX, actionY) == pointerText, "busy form advertised clickable button")
	require.That(t, m.formClick(closeX, actionY) == nil && m.form != nil && m.form.busy, "formClick closed busy form")
	require.That(t, m.formClick(b.fieldX(), actionY) == nil, "formClick resent while busy")

	// First Ctrl+C warns; second Ctrl+C quits even while busy.
	first := m.update(key('c', tea.ModCtrl))
	require.That(t, first == nil && !m.lastClear.IsZero() && !m.quitting, "first Ctrl+C while busy did not arm quit")
	second := m.update(key('c', tea.ModCtrl))
	require.That(t, second != nil && m.quitting, "second Ctrl+C while busy did not quit")
	m.quitting = false

	// Disconnecting clears busy so the user is never trapped.
	m.dropConnection()
	require.That(t, m.form != nil && !m.form.busy, "dropConnection left project form busy")
	press(t, m, key(tea.KeyEscape))
	require.That(t, m.form == nil, "form remained stuck after dropConnection")
	_ = d
}
