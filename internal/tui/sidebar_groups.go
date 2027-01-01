package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/sidebar"
)

func (m *Model) sidebarGroups() []sidebar.Group {
	s := m.sidebarScope()
	return sidebar.Groups(s.key, s.projects, m.opts.ExpandedProjects, m.tr("No project", "无项目"))
}

func (m *Model) saveExpandedProjects() {
	if err := config.SaveExpandedProjects(m.opts.ExpandedProjects); err != nil {
		m.fail(m.tr("Could not save expanded projects: ", "无法保存已展开的项目：") + err.Error())
	}
}

// Only an authoritative project list can invalidate saved roots. The empty
// suffix belongs to No project and other hosts have their own namespace.
func (m *Model) projectsChanged(s *daemonScope) tea.Cmd {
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

func (m *Model) toggleSidebarGroup(g sidebar.Group) tea.Cmd {
	s := m.sidebarScope()
	if !g.BelongsTo(s.key) || g.Root != "" && findProject(s.projects, proto.ProjectRef{Cwd: g.Root}, true) < 0 {
		return nil
	}
	keys := m.opts.ExpandedProjects
	if i := slices.Index(keys, g.Key); i >= 0 {
		m.opts.ExpandedProjects = slices.Delete(keys, i, i+1)
		delete(s.groupPages, g.Key)
	} else {
		m.opts.ExpandedProjects = append(keys, g.Key)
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

func (s *daemonScope) groupPager(g sidebar.Group) *recentPager {
	if s.groupPages == nil {
		s.groupPages = make(map[string]*recentPager)
	}
	if s.groupPages[g.Key] == nil {
		s.groupPages[g.Key] = &recentPager{root: g.Root}
	}
	return s.groupPages[g.Key]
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
		if !g.Expanded {
			continue
		}
		p := s.groupPager(g)
		if g.Root != "" {
			if !complete && !p.busy && len(p.pages) == 0 {
				cmds = append(cmds, m.loadRecent(m.workspace, g.Key, ""))
			}
			continue
		}
		if !refreshed && len(p.pages) != 0 {
			continue
		}
		next := p.next
		s.seedUnassigned(p)
		p.more = p.more && next == p.next
		cmds = append(cmds, m.resumeRecent(m.workspace, g.Key, len(s.recentPages.pages)))
	}
	return tea.Batch(cmds...)
}

// Cursor positions refer to the original rows, not the visible group subset.
func (s *daemonScope) groupRecent(g sidebar.Group) (*recentPager, []proto.SessionSummary) {
	if !g.BelongsTo(s.key) {
		return &recentPager{}, nil
	}
	p := s.groupPager(g)
	source, rows := p, p.rows
	if len(p.pages) == 0 {
		source, rows = &s.recentPages, s.recent
	}
	var out []proto.SessionSummary
	for _, row := range source.visibleRows(rows) {
		if sidebar.GroupRoot(s.projects, row) == g.Root {
			out = append(out, row)
		}
	}
	return p, out
}

// No project borrows its head from the workspace pager.
func (s *daemonScope) pagerBusy(p *recentPager) bool {
	return p.busy || p.root == "" && s.recentPages.busy
}

func (m *Model) moreGroup(g sidebar.Group) tea.Cmd {
	s := m.sidebarScope()
	p := s.groupPages[g.Key]
	if p == nil || s.pagerBusy(p) || p.next == "" || p.waitingStart() >= 0 {
		return nil
	}
	// An explicit click may skip at most five empty filtered pages in total.
	p.skip = 4
	return m.loadRecent(m.workspace, g.Key, p.next)
}

func (m *Model) lessGroup(g sidebar.Group) {
	s := m.sidebarScope()
	p := s.groupPages[g.Key]
	if p == nil || p.busy || p.waitingStart() >= 0 {
		return
	}
	p.expanded = false
	n := 1
	if g.Root == "" {
		n = len(s.recentPages.pages)
	}
	if len(p.pages) > n {
		p.next = p.pages[n].cursor
		p.rows = slices.Delete(p.rows, p.pages[n].start, len(p.rows))
		p.pages = slices.Delete(p.pages, n, len(p.pages))
	}
}
