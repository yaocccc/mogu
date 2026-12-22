package tui

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
)

// The foreground and a parked workspace each own their own cursor chain.
// Only Load more extends it; change hints refresh already loaded pages.
type recentPager struct {
	pages    []sessionPage
	next     string
	expanded bool

	version             uint64
	cursor              string
	busy, more, refresh bool
}

type sessionPage struct {
	cursor  string
	start   int
	pending bool
	waiting bool
}

// Pending can cover a whole search, even when this page already has titles.
// A completed lookup with no title, on the other hand, needs the real fallback.
func waitingForTitles(l proto.SessionsListResult) bool {
	return l.TitlesPending && (len(l.Sessions) == 0 || slices.ContainsFunc(l.Sessions, func(s proto.SessionSummary) bool {
		return summaryText(s) == ""
	}))
}

// Reuse only display text, never stale handles, permissions or action tokens.
func retainPageTitle(s *proto.SessionSummary, old proto.SessionSummary) {
	if s.LogicalID != "" && s.LogicalID == old.LogicalID && s.Modified == old.Modified &&
		s.Availability == old.Availability && summaryText(*s) == "" && summaryText(old) != "" {
		s.Name, s.FirstMessage = old.Name, old.FirstMessage
	}
}

// Keep raw rows available for --continue and for refreshing their cursor, but
// don't publish a partial page or allow paging past it.
func (p *recentPager) waitingStart() int {
	for _, page := range p.pages {
		if page.waiting {
			return page.start
		}
	}
	return -1
}

func (p *recentPager) cancel() {
	p.busy, p.more, p.refresh = false, false, false
}

func (m *Model) sidebarRecent() (*recentPager, *[]proto.SessionSummary) {
	ws := m.sidebarScope()
	return &ws.recentPages, &ws.recent
}

func (m *Model) moreRecent() tea.Cmd {
	p, _ := m.sidebarRecent()
	if p.busy || p.next == "" || p.waitingStart() >= 0 {
		return nil
	}
	return m.loadRecent(m.workspace, p.next)
}

// A membership change can replace an in-flight page without invalidating
// unrelated title reads or the debounced history refresh.
func (m *Model) currentRecent(r request) bool {
	return r.version == m.recentID && r.cwd == m.opts.Cwd && m.recentPages.version == m.historyVersion
}

// A nil scope means the foreground connection (even when a different
// daemon owns the sidebar). Watch requests never use that connection.
func (m *Model) loadRecent(s *daemonScope, cursor string) tea.Cmd {
	p, cwd := &m.recentPages, m.opts.Cwd
	var w *daemonWatch
	if s != nil {
		w = m.watches[s.key]
		if w == nil || w.conn == nil {
			return nil
		}
		p, cwd = &s.recentPages, s.cwd
	} else if m.conn == nil {
		return nil
	}
	if p.busy {
		if s != nil || p.version == m.historyVersion {
			p.refresh = true
			return nil
		}
		// A newer refresh invalidated the in-flight reply. Preserve the
		// user's Load more request until the first page validates its cursor.
		p.more = p.more || p.cursor != "" && p.cursor == p.next
		p.refresh = false
	}
	p.busy, p.cursor, p.version = true, cursor, m.historyVersion
	q := proto.SessionsListParams{Cwd: cwd, Indexed: true, Limit: sessionPageSize, Cursor: cursor}
	if s == nil {
		if !m.startup || !m.opts.Continue {
			q.AdditionalCwds = m.trees.paths
		}
		m.recentID++
		return m.call(request{method: proto.MethodSessionsList, version: m.recentID, cwd: cwd, cursor: cursor}, q)
	}
	q.AdditionalCwds = s.trees.paths
	discover := cursor == "" && s.trees.git && !s.trees.unsupported
	life, c := m.ctx, w.conn
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(life, 10*time.Second)
		defer cancel()
		v := watchRecentMsg{watch: w, cursor: cursor, cwd: cwd}
		if discover {
			var list proto.WorktreesListResult
			if c.Call(ctx, proto.MethodWorktreesList, proto.WorktreesListParams{Cwd: cwd}, &list) == nil && list.Worktrees != nil {
				q.AdditionalCwds = treePaths(cwd, list)
			}
		}
		v.paths = q.AdditionalCwds
		v.err = c.Call(ctx, proto.MethodSessionsList, q, &v.list)
		return v
	}
}

type watchRecentMsg struct {
	watch  *daemonWatch
	paths  []string
	cursor string
	cwd    string
	list   proto.SessionsListResult
	err    error
}

func (m *Model) watchRecentReady(v watchRecentMsg) tea.Cmd {
	s := m.parked[v.watch.item.key]
	// Drop replies superseded by a reconnect, a project change or a cancel.
	if s == nil || m.watches[s.key] != v.watch || s.cwd != v.cwd || !s.recentPages.busy || s.recentPages.cursor != v.cursor {
		return nil
	}
	if !slices.Equal(v.paths, s.trees.paths) {
		m.updateSideChoices(func() {
			s.trees.paths = v.paths
			s.recent, s.recentPages = nil, recentPager{refresh: s.recentPages.refresh}
			if s == m.workspace {
				m.side.historyOffset = 0
			}
		})
	}
	if v.err != nil {
		return m.recentFailed(s, v.cursor, v.err)
	}
	return m.mergeRecent(s, v.cursor, v.list)
}

func (m *Model) recentFailed(s *daemonScope, cursor string, err error) tea.Cmd {
	p := &cmp.Or(s, &m.daemonScope).recentPages
	p.cancel()
	var e *proto.Error
	if cursor != "" && errors.As(err, &e) && e.Reason == "list_changed" {
		p.next = "" // keep the current view until the replacement head arrives
		return m.loadRecent(s, "")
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

func (m *Model) mergeRecent(s *daemonScope, cursor string, l proto.SessionsListResult) tea.Cmd {
	scope := cmp.Or(s, &m.daemonScope)
	p, rows := &scope.recentPages, &scope.recent
	p.busy = false
	at := slices.IndexFunc(p.pages, func(page sessionPage) bool { return page.cursor == cursor })
	m.updateSideChoices(func() {
		if at >= 0 && l.TitlesPending {
			if start, end := p.pages[at].start, p.pages[at].start+len(l.Sessions); end <= len(*rows) {
				for i, old := range (*rows)[start:end] {
					retainPageTitle(&l.Sessions[i], old)
				}
			}
		}
		hadLater := at >= 0 && at+1 < len(p.pages)
		var truncated bool
		at, truncated = mergeSessionPage(&p.pages, rows, at, cursor, l.Next, l.TitlesPending, waitingForTitles(l), l.Sessions)
		if truncated {
			if hadLater || p.next != l.Next {
				p.more = false // queued input belonged to a different cursor
			}
			p.next = l.Next
		}
	})
	m.choice = min(m.choice, m.sideChoices().last())
	if p.refresh {
		p.refresh = false
		return m.loadRecent(s, "")
	}
	for _, page := range p.pages[at+1:] {
		if page.pending {
			return m.loadRecent(s, page.cursor)
		}
	}
	if p.more {
		p.more = false
		if p.next != "" && p.waitingStart() < 0 {
			return m.loadRecent(s, p.next)
		}
	}
	return nil
}
