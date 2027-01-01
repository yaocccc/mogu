package tui

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/sidebar"
)

// The foreground and a parked workspace each own their own cursor chain.
// Only Load more extends it; change hints refresh already loaded pages.
type recentPager struct {
	// Group chains keep raw pages here; status still uses daemonScope.recent.
	rows     []proto.SessionSummary
	root     string
	id       uint64
	skip     int
	pages    []sessionPage
	next     string
	expanded bool

	version             uint64
	cursor              string
	busy, more, refresh bool
}

type sessionPage struct {
	cursor  string
	version uint64 // foreground history version that actually supplied this page
	start   int
	pending bool
	waiting bool
	// Non-nil only while replacing a previously visible sidebar head.
	retained []proto.SessionSummary
}

// Pending can cover a whole search, even when this page already has titles.
// A completed lookup with no title, on the other hand, needs the real fallback.
func waitingForTitles(l proto.SessionsListResult) bool {
	return l.TitlesPending && (len(l.Sessions) == 0 || slices.ContainsFunc(l.Sessions, func(s proto.SessionSummary) bool {
		return summaryText(s) == ""
	}))
}

// Reuse only display text, never stale handles, permissions or action tokens.
// Report whether the row is the same version, even if it has no title.
func retainPageTitle(s *proto.SessionSummary, old proto.SessionSummary) bool {
	if s.LogicalID == "" || s.LogicalID != old.LogicalID || s.Modified != old.Modified || s.Availability != old.Availability {
		return false
	}
	if summaryText(*s) == "" && summaryText(old) != "" {
		s.IndexName, s.NativeName, s.Title = old.IndexName, old.NativeName, old.Title
	}
	return true
}

// When a deletion shifts rows, match by identity rather than page position.
// Keep raw rows for --continue and cursors, but publish only survivors until
// the new head has titles for the replacement rows.
func (p *recentPager) refreshTitles(rows []proto.SessionSummary, at int, incoming []proto.SessionSummary) []proto.SessionSummary {
	page := p.pages[at]
	end := len(rows)
	if at+1 < len(p.pages) {
		end = p.pages[at+1].start
	}
	previous := rows[page.start:end]
	if page.retained != nil {
		previous = page.retained
	}
	var retained []proto.SessionSummary
	if at == 0 && (!page.waiting || page.retained != nil) {
		retained = make([]proto.SessionSummary, 0, len(incoming))
	}
	for i := range incoming {
		for _, old := range previous {
			if !retainPageTitle(&incoming[i], old) {
				continue
			}
			if retained != nil {
				retained = append(retained, incoming[i])
			}
			break
		}
	}
	return retained
}

func (p *recentPager) visibleRows(rows []proto.SessionSummary) []proto.SessionSummary {
	if n := p.waitingStart(); n == 0 {
		return p.pages[0].retained
	} else if n > 0 {
		return rows[:n]
	}
	return rows
}

func (p *recentPager) refreshingHead() bool {
	return len(p.pages) > 0 && p.pages[0].retained != nil
}

// A continuation with pending titles hasn't revealed any new targets yet.
func (p *recentPager) visiblePages() int {
	for n, page := range p.pages {
		if page.waiting {
			return n
		}
	}
	return len(p.pages)
}

func (p *recentPager) waitingStart() int {
	if n := p.visiblePages(); n < len(p.pages) {
		return p.pages[n].start
	}
	return -1
}

func (p *recentPager) cancel() {
	p.busy, p.more, p.refresh = false, false, false
	p.skip = 0
}

func (s *daemonScope) cancelRecent() {
	s.recentPages.cancel()
	for _, p := range s.groupPages {
		p.cancel()
	}
}

func (s *daemonScope) pager(group string) *recentPager {
	if group == "" {
		return &s.recentPages
	}
	return s.groupPages[group]
}

func (m *Model) sidebarRecent() (*recentPager, *[]proto.SessionSummary) {
	ws := m.sidebarScope()
	return &ws.recentPages, &ws.recent
}

// A failed refresh or host switch can leave a usable cached tail.
// Its cursor is useful, but it cannot authorize a new parent.
func (m *Model) currentRecentPrefix() int {
	if len(m.recentPages.pages) == 0 && m.historyVersion != 0 {
		return 0
	}
	for _, page := range m.recentPages.pages {
		if page.version != m.historyVersion {
			return page.start
		}
	}
	return len(m.recent)
}

func (m *Model) moreRecent() tea.Cmd {
	p, _ := m.sidebarRecent()
	if p.busy || p.next == "" || p.waitingStart() >= 0 {
		return nil
	}
	return m.loadRecent(m.workspace, "", p.next)
}

// A request ID belongs to one cursor chain. A different group's load must
// neither supersede it nor accept its reply after a collapse and reopen.
func (m *Model) currentRecent(s *daemonScope, r request) bool {
	p := cmp.Or(s, &m.daemonScope).pager(r.group)
	return p != nil && p.busy && p.id == r.version && p.cursor == r.cursor &&
		(s != nil || p.version == m.historyVersion && (r.cwd == "" || r.cwd == m.opts.Cwd))
}

func (m *Model) refreshHistory(s *daemonScope) tea.Cmd {
	return tea.Batch(m.loadRecent(s, "", ""), m.refreshGroups(s))
}

func (m *Model) refreshGroups(s *daemonScope) tea.Cmd {
	scope := cmp.Or(s, &m.daemonScope)
	var cmds []tea.Cmd
	if scope == m.sidebarScope() && m.opts.SidebarByProject {
		for key, p := range scope.groupPages {
			if p.root == "" {
				// No project borrows this refresh's workspace head. Fence
				// the old reply now, not when that head finally arrives.
				p.more = p.more || p.busy && p.cursor == p.next
				p.busy = false
			} else if p.busy || len(p.pages) > 0 {
				cmds = append(cmds, m.loadRecent(s, key, ""))
			}
		}
	}
	return tea.Batch(cmds...)
}

// A nil scope means the foreground connection (even when a different
// daemon owns the sidebar). Watch requests never use that connection.
func (m *Model) loadRecent(s *daemonScope, group, cursor string) tea.Cmd {
	p := cmp.Or(s, &m.daemonScope).pager(group)
	var w *daemonWatch
	if s != nil {
		w = m.watches[s.key]
		if w == nil || w.conn == nil {
			return nil
		}
	} else if m.conn == nil {
		return nil
	}
	if p.busy {
		// Preserve an explicit continuation until the refreshed head
		// authenticates its cursor. Coalesce watch hints on the same socket.
		p.more = p.more || p.cursor != "" && p.cursor == p.next
		if s != nil || p.version == m.historyVersion {
			p.refresh = true
			return nil
		}
		p.refresh = false
	}
	p.busy, p.cursor, p.version, p.id = true, cursor, m.historyVersion, cmp.Or(s, &m.daemonScope).nextListID()
	q := proto.SessionsListParams{ProjectCwd: p.root, ByLastUser: true, Indexed: true, Limit: sessionPageSize, Cursor: cursor}
	r := request{method: proto.MethodSessionsList, version: p.id, group: group, cursor: cursor}
	if s == nil {
		if group == "" && m.startup && m.opts.Continue {
			q.ByLastUser = false // --continue uses activity in the exact working directory.
			q.Cwd, r.cwd = m.opts.Cwd, m.opts.Cwd
		}
		return m.call(r, q)
	}
	life, c := m.ctx, w.conn
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(life, 10*time.Second)
		defer cancel()
		v := watchRecentMsg{watch: w, req: r}
		v.err = c.Call(ctx, proto.MethodSessionsList, q, &v.list)
		return v
	}
}

type watchRecentMsg struct {
	watch *daemonWatch
	req   request
	list  proto.SessionsListResult
	err   error
}

func (m *Model) watchRecentReady(v watchRecentMsg) tea.Cmd {
	s := m.parked[v.watch.item.key]
	if s == nil || m.watches[s.key] != v.watch || !m.currentRecent(s, v.req) {
		return nil
	}
	// A workspace switch can leave the same watch online for live work.
	// Its old pages must not supersede a newer lookup on that socket.
	if s != m.workspace {
		s.cancelRecent()
		return nil
	}
	if v.err != nil {
		return m.recentFailed(s, v.req, v.err)
	}
	return m.mergeRecent(s, v.req, v.list)
}

func (m *Model) recentFailed(s *daemonScope, r request, err error) tea.Cmd {
	p := cmp.Or(s, &m.daemonScope).pager(r.group)
	if p.refresh {
		p.busy, p.refresh = false, false
		return m.loadRecent(s, r.group, "")
	}
	p.cancel()
	if s == nil && r.group == "" && r.cursor == "" {
		return m.resumeHead(nil)
	}
	var e *proto.Error
	if r.cursor != "" && errors.As(err, &e) && e.Reason == "list_changed" {
		p.next = "" // keep the current view until the replacement head arrives
		return m.loadRecent(s, r.group, "")
	}
	return nil
}

// mergeSessionPage updates cursor-chained page metadata and item slices in place
// when the next cursor and span still match, or truncates later pages otherwise.
func mergeSessionPage[T any](pages *[]sessionPage, items *[]T, at int, cursor, next string, pending, waiting bool, incoming []T) (idx int, truncated bool) {
	if at < 0 {
		if cursor == "" {
			*items = nil
		}
		at = len(*pages)
		*pages = append(*pages, sessionPage{cursor: cursor, start: len(*items)})
	}
	page := &(*pages)[at]
	page.pending, page.waiting = pending, waiting
	end := page.start + len(incoming)
	// An unchanged next cursor authenticates the remaining pages.
	if at+1 < len(*pages) && (*pages)[at+1].cursor == next && (*pages)[at+1].start == end {
		copy((*items)[page.start:end], incoming)
		return at, false
	}
	*pages = slices.Delete(*pages, at+1, len(*pages))
	*items = slices.Replace(*items, page.start, len(*items), incoming...)
	return at, true
}

func (m *Model) mergeRecent(s *daemonScope, r request, l proto.SessionsListResult) tea.Cmd {
	scope := cmp.Or(s, &m.daemonScope)
	p, cursor := scope.pager(r.group), r.cursor
	rows := &scope.recent
	if r.group != "" {
		rows = &p.rows
	}
	p.busy = false
	if p.refresh {
		p.refresh = false
		return m.loadRecent(s, r.group, "")
	}
	at := slices.IndexFunc(p.pages, func(page sessionPage) bool { return page.cursor == cursor })
	appending := at < 0 && cursor != ""
	// A continuation may point into an existing suffix on refresh, but
	// never back into its own prefix.
	if l.Next != "" {
		prefix := p.pages
		if at >= 0 {
			prefix = prefix[:at]
		}
		if l.Next == cursor || slices.ContainsFunc(prefix, func(page sessionPage) bool { return page.cursor == l.Next }) {
			l.Next = ""
		}
	}
	m.updateSideChoices(func() {
		var retained []proto.SessionSummary
		if at >= 0 && l.TitlesPending {
			retained = p.refreshTitles(*rows, at, l.Sessions)
		}
		scope.listedPage(l, r.version)
		hadLater := at >= 0 && at+1 < len(p.pages)
		var truncated bool
		at, truncated = mergeSessionPage(&p.pages, rows, at, cursor, l.Next, l.TitlesPending, waitingForTitles(l), l.Sessions)
		if !p.pages[at].waiting {
			retained = nil
		}
		p.pages[at].retained = retained
		if truncated {
			if hadLater || p.next != l.Next {
				p.more = false // queued input belonged to a different cursor
			}
			p.next = l.Next
		}
		if s == nil {
			p.pages[at].version = m.historyVersion
			m.hydrateTitles(slices.Concat(m.tabs, m.summaries), l.Sessions)
		} else {
			s.hydrateTitles(s.tabs, l.Sessions)
		}
	})
	m.choice = min(m.choice, m.sideChoices().last())
	if appending && p.skip > 0 && !slices.ContainsFunc(l.Sessions, func(row proto.SessionSummary) bool {
		return sidebar.GroupRoot(scope.projects, row) == p.root
	}) {
		p.skip--
		p.more = true
	}
	return m.resumeRecent(s, r.group, at+1)
}

// A head refresh authenticates the remaining cursors. Only pending titles
// and an explicit continuation require further reads.
func (m *Model) resumeRecent(s *daemonScope, group string, from int) tea.Cmd {
	scope := cmp.Or(s, &m.daemonScope)
	p := scope.pager(group)
	for _, page := range p.pages[from:] {
		if page.pending {
			return m.loadRecent(s, group, page.cursor)
		}
	}
	if p.more {
		p.more = false
		if p.next != "" && p.waitingStart() < 0 {
			return m.loadRecent(s, group, p.next)
		}
	}
	p.skip = 0
	if group == "" && scope == m.sidebarScope() {
		return m.startGroups(true)
	}
	return nil
}
