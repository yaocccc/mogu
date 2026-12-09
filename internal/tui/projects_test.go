package tui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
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

func TestProjectDropdownSwitchAddAndManage(t *testing.T) {
	bothSides(t, testProjectDropdown)
}

func testProjectDropdown(t *testing.T, right bool) {
	m, d := wideFixture(t)
	m.opts.SidebarRight = right
	projectDaemon(d, []proto.Project{{Name: "alpha", Cwd: "/home/u/alpha", LastUsed: 2}, {Name: "project", Cwd: "/project", LastUsed: 1}})
	d.on(proto.MethodFSDirs, func(f proto.Frame) (any, *proto.Error) {
		return proto.FSDirsResult{Dir: "/srv", Entries: []string{".hidden", "beta", "bin"}}, nil
	})
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	expect(t, d, proto.MethodProjectsList, nil)
	// The launch directory's project is selected; the header shows its name
	// and the number of projects.
	if m.selected.Name != "project" || m.form != nil {
		t.Fatalf("launch project not selected: %+v", m.selected)
	}
	mustContain(t, m, "󰉖 project", "2 ⌄")
	// /project opens the dropdown under the sidebar header, not centred.
	typeText(t, m, "/project")
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodProjectsList, nil)
	b := m.pickerBox()
	if m.picker == nil || b.x < m.sideX() || b.x+b.width > m.sideX()+m.lay.sideW {
		t.Fatalf("dropdown not in the sidebar: %+v side=%d", b, m.sideX())
	}
	mustContain(t, m, "alpha", "~/alpha", "+ Add Project…")
	// Switch: RECENTS, branch and drafts follow; the project becomes recent.
	press(t, m, key(tea.KeyUp), key(tea.KeyEnter))
	var use proto.ProjectRef
	expect(t, d, proto.MethodProjectsUse, &use)
	var list proto.SessionsListParams
	expect(t, d, proto.MethodSessionsList, &list)
	if use.Name != "alpha" || m.opts.Cwd != "/home/u/alpha" || list.Cwd != "/home/u/alpha" || m.cur.cwd != "/home/u/alpha" || m.picker != nil {
		t.Fatal(use, m.opts.Cwd, list)
	}
	mustContain(t, m, "󰉖 alpha")
	// Add Project: Name + Path with fs.dirs completion (hidden folders skipped).
	drain(t, m, m.openProjectPicker())
	press(t, m, key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyEnter))
	if m.form == nil || m.picker != nil {
		t.Fatal("add form not opened")
	}
	if fb := m.formBox(); fb.x < m.sideX() || fb.x+fb.width > m.sideX()+m.lay.sideW {
		t.Fatalf("form not in the sidebar: %+v", fb)
	}
	typeText(t, m, "beta")
	press(t, m, key(tea.KeyTab), key('u', tea.ModCtrl))
	typeText(t, m, "/srv/b")
	var q proto.FSDirsParams
	expect(t, d, proto.MethodFSDirs, &q)
	mustContain(t, m, "Tab: /srv/beta/")
	press(t, m, key(tea.KeyTab))
	if v := m.form.path.Value(); v != "/srv/beta/" {
		t.Fatal(v)
	}
	press(t, m, key(tea.KeyEnter))
	var add proto.ProjectAddParams
	expect(t, d, proto.MethodProjectsAdd, &add)
	if add.Name != "beta" || add.Cwd != "/srv/beta" || m.form != nil || m.opts.Cwd != "/srv/beta" || m.selected.Name != "beta" {
		t.Fatal(add, m.opts.Cwd, m.selected)
	}
	// The ⋯ menu: pin, rename, delete (delete asks, defaulting to 取消).
	drain(t, m, m.openProjectPicker())
	m.picker.selected = 2
	press(t, m, key(tea.KeyRight))
	mustContain(t, m, "置顶", "重命名", "删除")
	press(t, m, key(tea.KeyEnter))
	var pin proto.ProjectPinParams
	expect(t, d, proto.MethodProjectsPin, &pin)
	if !pin.Pinned || pin.Name != "beta" {
		t.Fatal(pin)
	}
	m.picker.selected = 2
	press(t, m, key(tea.KeyRight), key(tea.KeyDown), key(tea.KeyEnter))
	if m.form == nil || m.form.rename == nil {
		t.Fatal("rename form not opened")
	}
	press(t, m, key('u', tea.ModCtrl))
	typeText(t, m, "gamma")
	press(t, m, key(tea.KeyEnter))
	var rn proto.ProjectRenameParams
	expect(t, d, proto.MethodProjectsRename, &rn)
	if rn.Name != "beta" || rn.NewName != "gamma" || m.selected.Name != "gamma" {
		t.Fatal(rn, m.selected)
	}
	m.picker.selected = 2
	press(t, m, key(tea.KeyRight), key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyEnter))
	mustContain(t, m, "删除项目？", "不会删除目录或会话")
	press(t, m, key(tea.KeyEnter)) // default 取消
	noRequest(t, d)
	m.picker.selected = 2
	press(t, m, key(tea.KeyRight), key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyEnter), key('y'))
	var del proto.ProjectRef
	expect(t, d, proto.MethodProjectsDelete, &del)
	// Deleting the selected project falls back to the launch directory's.
	if del.Name != "gamma" || m.selected.Name != "project" || m.opts.Cwd != "/project" {
		t.Fatal(del, m.selected)
	}
	// Another client's change replaces the list.
	drain(t, m, event(m, proto.EventProjectsChanged, proto.ProjectsResult{Projects: []proto.Project{{Name: "project", Cwd: "/project"}, {Name: "zeta", Cwd: "/z"}}}))
	if len(m.projects) != 2 || m.projects[1].Name != "zeta" {
		t.Fatal(m.projects)
	}
	// Clicking outside the dropdown closes it.
	drain(t, m, m.openProjectPicker())
	drain(t, m, m.update(tea.MouseClickMsg{X: m.lay.mainX + 40, Y: 5, Button: tea.MouseLeft}))
	if m.picker != nil {
		t.Fatal("outside click kept the dropdown")
	}
}

func TestStartupAsksToNameTheProject(t *testing.T) {
	m, d := wideFixture(t)
	projectDaemon(d, []proto.Project{{Name: "elsewhere", Cwd: "/elsewhere", LastUsed: 3}})
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	expect(t, d, proto.MethodProjectsList, nil)
	if m.form == nil || !m.form.startup || m.form.name.Value() != "project" {
		t.Fatal("no setup form for an unknown launch directory")
	}
	mustContain(t, m, "Set up a project", "No project for this directory.", "Enter / Esc: create project")
	press(t, m, key(tea.KeyEscape)) // like pi-goui, Esc creates it too
	var add proto.ProjectAddParams
	expect(t, d, proto.MethodProjectsAdd, &add)
	if add.Name != "project" || add.Cwd != "/project" || m.selected.Cwd != "/project" || m.form != nil {
		t.Fatal(add, m.selected)
	}
}

func TestOlderDaemonWithoutProjects(t *testing.T) {
	m, d := wideFixture(t)
	d.on(proto.MethodProjectsList, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnknownMethod, Message: "unknown method"}
	})
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	if m.projectsKnown || m.form != nil || m.toast.level == levelError {
		t.Fatal("projects fallback failed")
	}
	mustContain(t, m, "󰉖 project", "/project")
	drain(t, m, m.openProjectPicker())
	if m.picker != nil || !strings.Contains(m.toast.text, "不支持项目列表") {
		t.Fatal("dropdown opened without projects support")
	}
}

func TestProjectDropdownFitsSmallScreens(t *testing.T) {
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
		m.form = nil
		m.openProjectForm(true, nil)
		checkGeometry(t, m, s[0], s[1])
	}
	_ = tea.Quit
}
