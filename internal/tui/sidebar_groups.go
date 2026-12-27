package tui

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
)

type sidebarGroup struct {
	key, name, root string
	expanded        bool
}

func (m *Model) sidebarGroups() []sidebarGroup {
	s := m.sidebarScope()
	seen := make(map[string]bool)
	var groups []sidebarGroup
	add := func(name, root string) {
		key := s.key + "\x00" + root
		groups = append(groups, sidebarGroup{key, name, root, slices.Contains(m.opts.ExpandedProjects, key)})
	}
	for _, project := range s.projects {
		root := filepath.Clean(project.Cwd)
		if filepath.IsAbs(root) && !seen[root] {
			seen[root] = true
			add(project.Name, root)
		}
	}
	add(m.tr("No project", "无项目"), "")
	return groups
}

// A recorded owner wins even when its checkout is itself a saved root.
// Without one, only an exact registered directory counts, never an ancestor.
func (s *daemonScope) groupRoot(row proto.SessionSummary) string {
	dir := cmp.Or(row.ProjectCwd, row.Cwd)
	if filepath.IsAbs(dir) && findProject(s.projects, proto.ProjectRef{Cwd: dir}, true) >= 0 {
		return filepath.Clean(dir)
	}
	return ""
}

func (m *Model) saveExpandedProjects() {
	if err := config.SaveExpandedProjects(m.opts.ExpandedProjects); err != nil {
		m.fail(m.tr("Could not save expanded projects: ", "无法保存已展开的项目：") + err.Error())
	}
}

// Only an authoritative project list can invalidate saved roots. The empty
// suffix belongs to No project and other hosts have their own namespace.
func (m *Model) projectsChanged(s *daemonScope) tea.Cmd {
	m.board.hosts = nil
	n := len(m.opts.ExpandedProjects)
	m.opts.ExpandedProjects = slices.DeleteFunc(m.opts.ExpandedProjects, func(key string) bool {
		root, ok := strings.CutPrefix(key, s.key+"\x00")
		if !ok || root == "" || findProject(s.projects, proto.ProjectRef{Cwd: root}, true) >= 0 {
			return false
		}
		delete(s.groupPages, key)
		return true
	})
	if len(m.opts.ExpandedProjects) != n {
		m.saveExpandedProjects()
	}
	if s == m.sidebarScope() {
		return m.startGroups(false)
	}
	return nil
}

func (m *Model) toggleSidebarGroup(g sidebarGroup) tea.Cmd {
	s := m.sidebarScope()
	if g.key != s.key+"\x00"+g.root || g.root != "" && findProject(s.projects, proto.ProjectRef{Cwd: g.root}, true) < 0 {
		return nil
	}
	keys := m.opts.ExpandedProjects
	if i := slices.Index(keys, g.key); i >= 0 {
		m.opts.ExpandedProjects = slices.Delete(keys, i, i+1)
		delete(s.groupPages, g.key)
	} else {
		m.opts.ExpandedProjects = append(keys, g.key)
	}
	m.saveExpandedProjects()
	return m.startGroups(false)
}

func (m *Model) setSidebarByProject(byProject bool) tea.Cmd {
	if m.opts.SidebarByProject == byProject {
		return nil
	}
	m.opts.SidebarByProject = byProject
	if err := config.SaveSidebarByProject(byProject); err != nil {
		m.fail(m.tr("Could not save sidebar grouping: ", "无法保存侧栏分组：") + err.Error())
	}
	if !byProject {
		m.groupPages = nil
		for _, s := range m.parked {
			s.groupPages = nil
		}
		return nil
	}
	return m.startGroups(false)
}

func (s *daemonScope) groupPager(g sidebarGroup) *recentPager {
	if s.groupPages == nil {
		s.groupPages = make(map[string]*recentPager)
	}
	if s.groupPages[g.key] == nil {
		s.groupPages[g.key] = &recentPager{root: g.root}
	}
	return s.groupPages[g.key]
}

// Borrow the loaded workspace prefix without sharing mutable rows or cursor
// state. A matching boundary authenticates any extra No project pages.
func (s *daemonScope) seedUnassigned(p *recentPager) {
	base := &s.recentPages
	n := len(base.pages)
	if len(p.pages) > n && p.pages[n].cursor == base.next && p.pages[n].start == len(s.recent) {
		copy(p.pages, base.pages)
		copy(p.rows, s.recent)
		return
	}
	p.pages, p.rows, p.next = slices.Clone(base.pages), slices.Clone(s.recent), base.next
}

func (m *Model) startGroups(refreshed bool) tea.Cmd {
	s := m.sidebarScope()
	if !m.opts.SidebarByProject || s.startup && m.opts.Continue || s.recentPages.busy {
		return nil
	}
	// If the workspace already fits in the loaded pages, filtering it is
	// sufficient. Never probe a collapsed project.
	loaded := len(s.recentPages.pages) > 0 || s.recent != nil
	if s.startup && !loaded {
		return nil
	}
	complete := loaded && s.recentPages.next == ""
	var cmds []tea.Cmd
	for _, g := range m.sidebarGroups() {
		if !g.expanded {
			continue
		}
		p := s.groupPager(g)
		if g.root != "" {
			if !complete && !p.busy && len(p.pages) == 0 {
				cmds = append(cmds, m.loadRecent(m.workspace, g.key, ""))
			}
			continue
		}
		if !refreshed && len(p.pages) != 0 {
			continue
		}
		next := p.next
		s.seedUnassigned(p)
		p.more = p.more && next == p.next
		cmds = append(cmds, m.resumeRecent(m.workspace, g.key, len(s.recentPages.pages)))
	}
	return tea.Batch(cmds...)
}

// Publish only complete pages. Cursor positions refer to the original rows,
// not the subset that belongs to this group.
func (m *Model) groupRecent(g sidebarGroup) (*recentPager, []proto.SessionSummary) {
	s := m.sidebarScope()
	if g.key != s.key+"\x00"+g.root {
		return &recentPager{}, nil
	}
	p := s.groupPager(g)
	source, rows := p, p.rows
	if len(p.pages) == 0 {
		source, rows = &s.recentPages, s.recent
	}
	if at := source.waitingStart(); at >= 0 {
		rows = rows[:at]
	}
	var out []proto.SessionSummary
	for _, row := range rows {
		if s.groupRoot(row) == g.root {
			out = append(out, row)
		}
	}
	return p, out
}

// No project borrows its head from the workspace pager.
func (s *daemonScope) pagerBusy(p *recentPager) bool {
	return p.busy || p.root == "" && s.recentPages.busy
}

func (m *Model) moreGroup(g sidebarGroup) tea.Cmd {
	s := m.sidebarScope()
	p := s.groupPages[g.key]
	if p == nil || s.pagerBusy(p) || p.next == "" || p.waitingStart() >= 0 {
		return nil
	}
	// An explicit click may skip at most five empty filtered pages in total.
	p.skip = 4
	return m.loadRecent(m.workspace, g.key, p.next)
}

func (m *Model) lessGroup(g sidebarGroup) {
	s := m.sidebarScope()
	p := s.groupPages[g.key]
	if p == nil || p.busy || p.waitingStart() >= 0 {
		return
	}
	p.expanded = false
	n := 1
	if g.root == "" {
		n = len(s.recentPages.pages)
	}
	if len(p.pages) > n {
		p.next = p.pages[n].cursor
		p.rows = slices.Delete(p.rows, p.pages[n].start, len(p.rows))
		p.pages = slices.Delete(p.pages, n, len(p.pages))
	}
}
