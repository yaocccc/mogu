package tui

import (
	"cmp"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/sidebar"
)

// Startup rows have a frozen, client-clock activity time. Later insertions
// have a sequence number instead, independent of the daemon clock.
type activeOrder struct {
	seq int
	at  int64
	tie int
}

func compareActive(a, b *tab) int {
	return cmp.Or(cmp.Compare(b.order.seq, a.order.seq), cmp.Compare(b.order.at, a.order.at), cmp.Compare(cmp.Or(a.order.tie, a.id), cmp.Or(b.order.tie, b.id)))
}

func (m *Model) newOrder() activeOrder {
	m.activeSeq++
	return activeOrder{seq: m.activeSeq}
}

// A live update can arrive before the reply that binds a transcript to
// its logical ID. Replace the summary in place rather than listing it twice.
func (m *Model) absorbSummary(t *tab) {
	if t.logicalID == "" || t.activeHidden {
		return
	}
	if card := m.takeSummary(recentTarget{logicalID: t.logicalID, session: t.session}); card != nil {
		t.order = card.order
	}
}

func (m *Model) takeSummary(r recentTarget) *tab {
	// Discovery can bridge an unbound handle, but a path isn't a live card.
	want := sessionRef{id: r.logicalID, handle: r.session}
	i := slices.IndexFunc(m.summaries, func(t *tab) bool {
		return want.match(sessionRef{id: t.logicalID, handle: t.session}) != noMatch
	})
	if i < 0 {
		return nil
	}
	t := m.summaries[i]
	m.summaries = slices.Delete(m.summaries, i, i+1)
	return t
}

func (m *Model) dropSummary(id string) {
	m.takeSummary(recentTarget{logicalID: id})
}

func summaryCard(r proto.SessionInfo) parkedCard {
	c := parkedCard{backend: sessionOwnerBackend(r.Source, r.BackendID), status: sidebar.RunningStatus(r)}
	if r.WorkingStartedAt > 0 {
		c.started = time.UnixMilli(r.WorkingStartedAt)
	}
	return c
}

func (m *Model) addSummary(s *daemonScope, r proto.SessionInfo, at int64) *tab {
	m.nextID++
	t := &tab{id: m.nextID, cwd: r.Cwd, logicalID: r.LogicalID, file: r.File, explicit: true, summary: &r}
	if s.cards == nil || t.logicalID == "" {
		t.session = r.Session
	}
	t.order.tie = t.id
	if at != 0 {
		t.order.at = at - s.skew.Milliseconds()
	}
	s.tabs = append(s.tabs, t)
	if s.cards != nil {
		s.cards[t] = summaryCard(r)
	}
	return t
}

// The foreground keeps summaries outside m.tabs so reconnect and history
// hydration never open a transcript for a card.
func (m *Model) activeScope() *daemonScope {
	s := m.currentScope()
	s.tabs = slices.Concat(s.tabs, m.summaries)
	return s
}

func (m *Model) keepSummaries(s *daemonScope) {
	m.summaries = m.summaries[:0]
	for _, t := range s.tabs {
		if t.summary != nil {
			m.summaries = append(m.summaries, t)
		}
	}
}

// An indexed ID lookup is never paged. Missing rows are final only in a complete reply.
func completeTitleList(list proto.SessionsListResult) bool {
	return list.Sessions != nil && list.Total == len(list.Sessions) && list.Next == ""
}

// A live writer can disappear before the sidebar's cached page or parent
// summary is replaced. Keep the hide until a fresh list or live row wins.
func (s *daemonScope) hideUntilListed(id string) {
	if s.hidden == nil {
		s.hidden = make(map[string]bool)
	}
	s.hidden[id] = true
}

// A parent can be off-page and have no open handle. Keep its list
// metadata only for the lifetime of the child's activity, never as a tab.
func (s *daemonScope) setLive(live []proto.SessionInfo) bool {
	oldLive := s.running
	s.running = live
	// A writer leaving the live set does not restore a session. Carry
	// its last hide forward unless the new snapshot still owns the ID.
	for i := range oldLive {
		if r := &oldLive[i]; r.Hidden && r.LogicalID != "" {
			s.hideUntilListed(r.LogicalID)
		}
	}
	parents := make(map[string]proto.SessionSummary)
	discovered := false
	for _, r := range live {
		delete(s.hidden, r.LogicalID)
		if id := r.DelegatedBy; id != "" && sidebar.VisibleStatus(r) != "" {
			cached, known := s.parents[id]
			parents[id] = cached
			discovered = discovered || !known
		}
	}
	if len(parents) > 0 {
		// A parent's title can outlive its writer. Its visibility must
		// survive with it, even when the next snapshot has only children.
		for _, r := range live {
			if _, parent := parents[r.LogicalID]; parent && r.Hidden {
				s.hideUntilListed(r.LogicalID)
			}
		}
		if s.cards == nil || discovered {
			for _, h := range s.recent {
				id := h.LogicalID
				if cached, ok := parents[id]; ok && cached.LogicalID == "" {
					// A parked page can confirm a past send, not current
					// visibility. Leave the ID empty to require a lookup.
					if s.cards != nil {
						h = proto.SessionSummary{LastUserAt: max(h.LastUserAt, cached.LastUserAt)}
					}
					parents[id] = h
				}
			}
		}
	}
	previous := s.parents
	s.parents = parents
	for id, h := range parents {
		if _, known := previous[id]; !known && h.LogicalID == "" {
			return true
		}
	}
	if s.cards != nil && len(parents) > 0 {
		// A change hint while the writer was present could not check
		// its indexed visibility. Do so once when the writer leaves.
		for i := range oldLive {
			id := oldLive[i].LogicalID
			if _, parent := parents[id]; parent && !s.hasWriter(id) {
				return true
			}
		}
	}
	return false
}

func (s *daemonScope) hasWriter(id string) bool {
	for i := range s.running {
		if s.running[i].LogicalID == id {
			return true
		}
	}
	return false
}

// Only listed rows confirm visibility on a page. An absent ID may
// simply be on another page or in a different project.
func (s *daemonScope) listedPage(list proto.SessionsListResult) {
	for _, row := range list.Sessions {
		s.listedVisible(row, list.TitlesPending)
	}
}

func (s *daemonScope) listedVisible(row proto.SessionSummary, pending bool) {
	id := row.LogicalID
	if cached, parent := s.parents[id]; parent {
		if row.DelegatedBy != "" {
			return
		}
		if pending {
			retainPageTitle(&row, cached)
		}
		// Title lookups need not include the byLastUser page's send time.
		row.LastUserAt = max(row.LastUserAt, cached.LastUserAt)
		s.parents[id] = row
		if s.hasWriter(id) {
			return // the live writer owns visibility until it leaves
		}
	}
	delete(s.hidden, id)
}

// When the index changes, even a known parent may have been archived
// without a writer to report Hidden in sessions.live.
func (s *daemonScope) parentLookups(refresh bool) map[string]int {
	ids := make(map[string]int)
	for id, row := range s.parents {
		if row.LogicalID == "" || refresh && !s.hasWriter(id) {
			ids[id] = 0 // no requesting tab
		}
	}
	return ids
}

func (m *Model) acceptLive(live []proto.SessionInfo) tea.Cmd {
	first := !m.openedLive
	var cmds []tea.Cmd
	m.updateSideChoices(func() {
		if m.setLive(live) && m.conn != nil {
			cmds = append(cmds, m.requestTitles(m.parentLookups(false)))
		}
		s := m.activeScope()
		m.mergeLive(s, live, true, true)
		m.keepSummaries(s)
		m.pruneResume()
		m.openedLive = true
		if !first {
			return
		}
		// Subscribe to the newest live rows only, once per foreground daemon.
		rows := slices.Clone(m.summaries)
		slices.SortFunc(rows, compareActive)
		for _, t := range rows[:min(len(rows), maxBackground)] {
			r := t.summary
			cmds = append(cmds, m.openTarget(recentTarget{logicalID: r.LogicalID, file: r.File, session: r.Session, cwd: r.Cwd, source: sessionOwnerBackend(r.Source, r.BackendID)}, false))
		}
	})
	return tea.Batch(cmds...)
}

// Reconcile a full live snapshot for either a foreground or parked host.
// A stable card stays in the local list after its run ends.
func (m *Model) mergeLive(s *daemonScope, live []proto.SessionInfo, same, handles bool) bool {
	active := make(map[*tab]string)
	byKey := make(map[string]*tab)
	for _, t := range s.tabs {
		if key := historyKey(t.logicalID, ""); key != "" {
			byKey[key] = t
		}
		if same && t.session != "" {
			byKey["handle:"+t.session] = t
		}
	}

	var added activeOrder
	for _, r := range live {
		if r.Session == "" {
			continue
		}
		stable := historyKey(r.LogicalID, "")
		t := byKey[stable]
		if t == nil {
			t = byKey["handle:"+r.Session]
			if t != nil && t.logicalID != "" && r.LogicalID != "" && t.logicalID != r.LogicalID {
				t = nil
			}
		}
		if r.DelegatedBy != "" {
			if t != nil {
				t.delegatedBy = r.DelegatedBy
			}
			continue
		}
		if t != nil {
			t.activeHidden = r.Hidden
		}
		if r.Hidden {
			if t != nil {
				delete(s.cards, t)
			}
			continue
		}
		status := sidebar.RunningStatus(r)
		at := cmp.Or(r.Modified, r.WorkingStartedAt)
		if t == nil {
			if status == "" || stable == "" && !handles {
				continue
			}
			t = m.addSummary(s, r, at)
			if s.openedLive {
				if added.seq == 0 {
					added = m.newOrder()
				}
				t.order.seq = added.seq
			}
		} else if t.logicalID == "" && stable != "" {
			t.logicalID, t.file = r.LogicalID, r.File
			if t.summary != nil && s.cards != nil {
				delete(byKey, "handle:"+t.session)
				t.session = ""
			}
		}
		if stable != "" {
			byKey[stable] = t
		}
		if t.session != "" {
			byKey["handle:"+t.session] = t
		}
		if t.summary != nil {
			if status == "" && sidebar.RunningStatus(*t.summary) != "" {
				t.unread = true
			}
			t.summary, t.pendingTitle = &r, nil
			t.cwd = cmp.Or(r.Cwd, t.cwd)
			if s.cards == nil {
				t.session = r.Session
			}
		}
		if s.cards != nil {
			if t.summary == nil && r.Title != "" {
				t.listTitle = titleSource{liveTitle(r), r.IndexName != ""}
			}
			card := summaryCard(r)
			old := s.cards[t]
			card.backend = cmp.Or(card.backend, old.backend)
			if card.backend == old.backend {
				card.backendLabel = old.backendLabel
			}
			card.status = old.status
			s.cards[t] = card
		}
		active[t] = status
	}
	needTitles := false
	s.tabs = slices.DeleteFunc(s.tabs, func(t *tab) bool {
		if t.summary == nil {
			return false
		}
		_, present := active[t]
		if t.activeHidden || (active[t] == "" && t.logicalID == "") {
			delete(s.cards, t)
			return true
		}
		if !present && sidebar.RunningStatus(*t.summary) != "" {
			t.unread = true
		}
		if !present && (t.summary.Session != "" || t.summary.Status != proto.StatusIdle) {
			t.session = ""
			t.summary.Session, t.summary.Status, t.summary.Phase, t.summary.WorkingStartedAt = "", proto.StatusIdle, "", 0
			if s.needsSummaryTitle(t) {
				t.pendingTitle = t.summary
				needTitles = true
			}
		}
		return false
	})
	for t, card := range s.cards {
		status := active[t]
		if !t.isChild() && status == "" && (card.status == "working" || card.status == "input") {
			t.unread = true
		}
		if status == "" {
			card.started = time.Time{}
			status = t.cardStatus()
		}
		card.status = status
		s.cards[t] = card
	}
	return needTitles
}
