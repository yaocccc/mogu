package tui

import (
	"cmp"
	"maps"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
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

func (m *Model) saveTab(t *tab, modified int64) {
	if t.logicalID == "" || t.cachedID == t.logicalID || t.activeHidden {
		return
	}
	if card := m.takeSummary(recentTarget{logicalID: t.logicalID, session: t.session}); card != nil {
		t.order = card.order
	}
	old := t.cachedID
	t.cachedID = t.logicalID
	_ = config.UpdateActive(m.daemonKey(), map[string]int64{t.logicalID: cmp.Or(modified, time.Now().Add(m.skew).UnixMilli())}, old)
}

func (m *Model) forgetActive(key string, t *tab) {
	if t.cachedID != "" {
		_ = config.UpdateActive(key, nil, t.cachedID)
		t.cachedID = ""
	}
}

func (m *Model) takeSummary(r recentTarget) *tab {
	i := slices.IndexFunc(m.summaries, func(t *tab) bool {
		if r.logicalID != "" && t.logicalID != "" {
			return t.logicalID == r.logicalID
		}
		return r.session != "" && t.session == r.session
	})
	if i < 0 {
		return nil
	}
	t := m.summaries[i]
	m.summaries = slices.Delete(m.summaries, i, i+1)
	return t
}

func (m *Model) dropSummary(id string) {
	if t := m.takeSummary(recentTarget{logicalID: id}); t != nil {
		m.forgetActive(m.daemonKey(), t)
	}
}

func (m *Model) summaryCard(r proto.SessionInfo) parkedCard {
	c := parkedCard{title: cmp.Or(line(liveTitle(r)), m.tr("Untitled session", "未命名会话")), backend: sessionOwnerBackend(r.Source, r.BackendID), status: runningStatus(r)}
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
		s.cards[t] = m.summaryCard(r)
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

func activeQuery[V any](entries map[string]V) proto.SessionsListParams {
	return proto.SessionsListParams{LogicalIDs: slices.Sorted(maps.Keys(entries)), Indexed: true}
}

// An indexed ID lookup is never paged. Missing rows are final only in a complete reply.
func completeActiveList(list proto.SessionsListResult) bool {
	return list.Sessions != nil && list.Total == len(list.Sessions) && list.Next == ""
}

func (m *Model) acceptLive(live []proto.SessionInfo) tea.Cmd {
	first := !m.openedLive
	var cache map[string]int64
	if first {
		cache = config.ActiveSessions(m.daemonKey())
	}
	var cmds []tea.Cmd
	m.updateSideChoices(func() {
		for _, r := range live {
			delete(m.hidden, r.LogicalID)
		}
		m.running = live
		pruneClosed(m.closedLive, live, true)
		s := m.activeScope()
		m.mergeLive(s, live, true, true, cache)
		m.keepSummaries(s)
		m.openedLive = true
		if !first {
			return
		}
		if len(cache) > 0 {
			cmds = append(cmds, m.call(request{method: proto.MethodSessionsList, activeCache: cache}, activeQuery(cache)))
		}
		// Cached idle rows never need a subscription. Spend the budget on
		// the newest live rows only, once per foreground daemon.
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
func (m *Model) mergeLive(s *daemonScope, live []proto.SessionInfo, same, handles bool, cache map[string]int64) {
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
	add := map[string]int64{}
	var remove []string

	var added activeOrder
	for _, r := range live {
		if r.Session == "" {
			continue
		}
		stable := historyKey(r.LogicalID, "")
		t := byKey[stable]
		if t == nil {
			t = byKey["handle:"+r.Session]
		}
		if t != nil {
			t.activeHidden = r.Hidden
		}
		if r.Hidden {
			if t != nil {
				t.cachedID = ""
				delete(s.cards, t)
			}
			if _, ok := cache[r.LogicalID]; r.LogicalID != "" && (t != nil || ok) {
				remove = append(remove, r.LogicalID)
			}
			continue
		}
		status := runningStatus(r)
		at := cmp.Or(r.Modified, r.WorkingStartedAt, cache[r.LogicalID])
		if t == nil {
			closed := s.closedLive[liveKey(r)]
			if status == "" || closed != "" && closed != "reminder" || stable == "" && !handles {
				continue
			}
			t = m.addSummary(s, r, at)
			t.reminder = closed == "reminder"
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
		if !t.reminder && t.logicalID != "" && t.cachedID != t.logicalID {
			t.cachedID = t.logicalID
			if _, restoring := cache[t.logicalID]; !restoring {
				add[t.logicalID] = at
			}
		}
		if stable != "" {
			byKey[stable] = t
		}
		if t.session != "" {
			byKey["handle:"+t.session] = t
		}
		if t.summary != nil {
			t.summary = &r
			t.cwd = cmp.Or(r.Cwd, t.cwd)
			if s.cards == nil {
				t.session = r.Session
			}
		}
		if s.cards != nil {
			card := m.summaryCard(r)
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
	_ = config.UpdateActive(s.key, add, remove...)
	s.tabs = slices.DeleteFunc(s.tabs, func(t *tab) bool {
		if t.summary == nil {
			return false
		}
		_, present := active[t]
		if t.activeHidden || (t.reminder && active[t] != "input") || (active[t] == "" && t.logicalID == "") {
			delete(s.cards, t)
			return true
		}
		if !present {
			t.session = ""
			t.summary.Session, t.summary.Status, t.summary.Phase, t.summary.WorkingStartedAt = "", proto.StatusIdle, "", 0
		}
		return false
	})
	for t, card := range s.cards {
		status := active[t]
		if status == "" && (card.status == "working" || card.status == "input") {
			t.unread = true
		}
		if status == "" {
			card.started = time.Time{}
			status = m.cardStatus(t)
		}
		card.status = status
		s.cards[t] = card
	}
}

// Only a complete, scoped result may invalidate entries. The daemon
// returns an explicit empty array when none of the IDs still exist.
func (m *Model) restoreActive(s *daemonScope, cache map[string]int64, list proto.SessionsListResult) {
	if !completeActiveList(list) {
		return
	}
	verified := map[string]int64{}
	for _, r := range list.Sessions {
		_, duplicate := verified[r.LogicalID]
		if _, ok := cache[r.LogicalID]; !ok || duplicate {
			return
		}
		verified[r.LogicalID] = cmp.Or(r.Modified, cache[r.LogicalID])
	}
	if s == nil {
		s = m.activeScope()
		defer m.keepSummaries(s)
	}
	seen := map[string]bool{}
	for _, t := range s.tabs {
		seen[t.logicalID] = true
	}
	for _, r := range s.running {
		id := r.LogicalID
		if r.Hidden {
			seen[id] = true
			delete(verified, id)
		} else if seen[id] {
			verified[id] = cmp.Or(r.Modified, r.WorkingStartedAt, verified[id], cache[id])
		}
	}
	// Use the requested snapshot, not a second disk read: new live rows
	// may have evicted older entries while this batch was in flight.
	for _, r := range list.Sessions {
		id := r.LogicalID
		if seen[id] || s.hidden[id] || s.closedLive[historyKey(id, "")] != "" {
			continue
		}
		info := proto.SessionInfo{LogicalID: id, File: r.File, NativeID: r.NativeID, Source: r.Source, Name: r.Name, Title: r.FirstMessage, Cwd: r.Cwd, ProjectCwd: r.ProjectCwd, Modified: r.Modified, Status: proto.StatusIdle}
		t := m.addSummary(s, info, verified[id])
		t.cachedID = id
		if list.TitlesPending && s.needsSummaryTitle(t) {
			t.pendingTitle = t.summary
		}
	}
	_ = config.ValidateActive(s.key, cache, verified)
}
