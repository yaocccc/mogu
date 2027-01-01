package tui

import (
	"slices"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/sidebar"
)

type parentVisibility uint8

const (
	parentUnverified parentVisibility = iota
	parentVisible
	parentArchived
)

// Activity belongs to the live snapshot. Evidence belongs to the logical
// ID, even if its last child finishes before the reply. Never use a tab ID,
// a cached title, or the state of another lookup as evidence of visibility.
type parentState struct {
	row        proto.SessionSummary
	version    uint64
	visibility parentVisibility
}

func (s *daemonScope) nextListID() uint64 {
	s.listID++
	return s.listID
}

func (s *daemonScope) hasWriter(id string) bool {
	for i := range s.running {
		if s.running[i].LogicalID == id {
			return true
		}
	}
	return false
}

// Keep a confirmed hide after its writer leaves. A fresh live row or
// a newer positive index result can restore the session.
func (s *daemonScope) hideUntilListed(id string) {
	if s.hidden == nil {
		s.hidden = make(map[string]bool)
	}
	s.hidden[id] = true
	if p := s.parents[id]; p != nil {
		p.visibility, p.version = parentArchived, s.nextListID()
	}
}

func (s *daemonScope) visibility(id string) parentVisibility {
	if s.hidden[id] {
		return parentArchived
	}
	if p := s.parents[id]; p != nil {
		return p.visibility
	}
	return parentVisible
}

// After retirement only keep evidence that can still affect a cached
// target. An older page may be on its way to creating one.
func (s *daemonScope) retainsParent(id string, summaries []*tab) bool {
	tabMatches := func(t *tab) bool { return t.logicalID == id }
	rowMatches := func(row proto.SessionSummary) bool { return row.LogicalID == id }
	if s.recentPages.busy || slices.ContainsFunc(s.tabs, tabMatches) ||
		slices.ContainsFunc(summaries, tabMatches) || slices.ContainsFunc(s.recent, rowMatches) {
		return true
	}
	for _, page := range s.groupPages {
		if page.busy || slices.ContainsFunc(page.rows, rowMatches) {
			return true
		}
	}
	return false
}

func (s *daemonScope) setLive(live []proto.SessionInfo, summaries []*tab, currentPrefix int) bool {
	oldLive := s.running
	s.running = live
	parents := make(map[string]*parentState)
	for _, r := range live {
		if id := r.DelegatedBy; id != "" && sidebar.VisibleStatus(r) != "" {
			parents[id] = nil
		}
	}
	for _, r := range oldLive {
		if r.Hidden && r.LogicalID != "" {
			s.hideUntilListed(r.LogicalID)
		}
		if _, active := parents[r.DelegatedBy]; active && sidebar.VisibleStatus(r) != "" {
			parents[r.DelegatedBy] = s.parents[r.DelegatedBy]
		}
	}
	for _, r := range live {
		delete(s.hidden, r.LogicalID)
	}
	need, discovered := false, false
	for id, p := range parents {
		if p != nil {
			continue // still active; keep its own pending or settled evidence
		}
		if prior := s.parents[id]; prior != nil {
			parents[id] = prior
			if s.cards != nil {
				// An earlier activation cannot authorize this one.
				prior.version, prior.visibility = s.nextListID(), parentUnverified
				need = true
			}
		} else {
			discovered = true
		}
	}
	// Only a newly discovered parent can take its initial state from
	// foreground history. A parked page proves only a past send.
	if discovered {
		for i, row := range s.recent {
			id := row.LogicalID
			if p, child := parents[id]; child && p == nil {
				p = &parentState{version: s.nextListID()}
				p.row.LastUserAt = row.LastUserAt
				if i < currentPrefix {
					p.row, p.visibility = row, parentVisible
				}
				parents[id] = p
			}
		}
	}
	for id, p := range parents {
		if p == nil {
			p = &parentState{version: s.nextListID()}
			parents[id] = p
		}
		if s.hidden[id] {
			p.visibility = parentArchived
		}
		need = need || s.parents[id] == nil && p.row.LogicalID == ""
	}
	for id, p := range s.parents {
		if parents[id] == nil && s.retainsParent(id, summaries) {
			parents[id] = p
		}
	}
	s.parents = parents
	if len(parents) == 0 {
		return false
	}
	for _, r := range live {
		if p := parents[r.LogicalID]; p != nil {
			p.version, p.visibility = s.nextListID(), parentVisible
			if r.Hidden {
				s.hideUntilListed(r.LogicalID)
			}
		}
	}
	if s.cards != nil {
		for _, r := range oldLive {
			if p := parents[r.LogicalID]; p != nil && !s.hasWriter(r.LogicalID) {
				// A hint while the writer was present could not check
				// indexed visibility. Check it once when the writer exits.
				p.version, p.visibility = s.nextListID(), parentUnverified
				need = true
			}
		}
	}
	return need
}

// The old connection no longer vouches even for a live writer.
func (s *daemonScope) detachParents() {
	for _, p := range s.parents {
		if p.visibility == parentVisible {
			p.visibility = parentUnverified
		}
	}
}

// Only an index change supersedes all writerless parents. Discovering
// a different child does not supersede an earlier ID.
func (s *daemonScope) recheckParents() {
	for id, p := range s.parents {
		if s.hasWriter(id) {
			continue
		}
		p.version = s.nextListID()
		if p.visibility == parentVisible {
			p.visibility = parentUnverified
		}
	}
}

func (s *daemonScope) parentLookups(refresh bool) map[string]int {
	ids := make(map[string]int)
	for id, p := range s.parents {
		// A retained card can still be archived after the child ends.
		// Missing metadata alone does not invalidate a known archive.
		if s.hasWriter(id) {
			if p.row.LogicalID == "" {
				ids[id] = 0
			}
		} else if refresh || p.visibility == parentUnverified {
			ids[id] = 0
		}
	}
	return ids
}

// Pages, picker reads and ID batches use the same daemon-local issuance
// order. A page says nothing about IDs outside it; only a complete ID
// lookup may confirm absence.
func (s *daemonScope) listedPage(list proto.SessionsListResult, version uint64) {
	if version == 0 {
		version = s.nextListID()
	}
	for i, row := range list.Sessions {
		id := row.LogicalID
		if p := s.parents[id]; p != nil {
			if version < p.version {
				if p.visibility == parentVisible && p.row.LogicalID == id {
					list.Sessions[i] = p.row
				}
				continue
			}
			p.version = version
		}
		s.listedVisible(row, list.TitlesPending)
	}
}

func (s *daemonScope) listedVisible(row proto.SessionSummary, pending bool) {
	id := row.LogicalID
	if p := s.parents[id]; p != nil {
		if row.DelegatedBy != "" {
			return
		}
		if pending {
			retainPageTitle(&row, p.row)
		}
		row.LastUserAt = max(row.LastUserAt, p.row.LastUserAt)
		p.row = row
		if s.hasWriter(id) {
			return
		}
		p.visibility = parentVisible
	}
	delete(s.hidden, id)
}

func (s *daemonScope) beginTitles(ids map[string]int) uint64 {
	version := s.nextListID()
	for id := range ids {
		if p := s.parents[id]; p != nil {
			p.version = version
		}
	}
	return version
}

// Validate the response against the original request before dropping
// superseded IDs. Unrelated rows cannot prove that a parent is absent.
func (s *daemonScope) currentTitles(ids map[string]int, version uint64, rows []proto.SessionSummary) {
	for _, row := range rows {
		if _, ok := ids[row.LogicalID]; !ok {
			clear(ids)
			return
		}
	}
	for id := range ids {
		if p := s.parents[id]; p != nil && version < p.version {
			delete(ids, id)
		}
	}
}

func (s *daemonScope) updateTitles(tabs []*tab, requested map[string]int, list proto.SessionsListResult) {
	if !completeTitleList(list) {
		return
	}
	rows := make(titleRows, len(list.Sessions))
	rows.add(list.Sessions)
	if len(rows) != len(list.Sessions) {
		return // duplicate IDs are not a complete accounting
	}
	for id := range requested {
		if s.parents[id] == nil {
			continue
		}
		if row := rows[id]; row != nil {
			s.listedVisible(*row, list.TitlesPending)
		} else if !s.hasWriter(id) {
			s.parents[id].visibility = parentArchived
		}
	}
	for _, t := range tabs {
		target, ok := requested[t.logicalID]
		if !ok || target != 0 && target != t.id {
			continue
		}
		// A visibility check can also carry an indexed rename, even
		// when an idle card already has a title.
		pending := target == t.id && t.pendingTitle != nil
		if pending || t.summary != nil && s.parents[t.logicalID] != nil {
			s.applyHistoryTitle(t, rows[t.logicalID])
		}
		if pending && !list.TitlesPending {
			t.pendingTitle = nil
		}
	}
}
