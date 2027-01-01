package tui

import (
	"maps"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/input"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/sidebar"
	"github.com/yaocccc/mogu/internal/view"
)

// tab is one entry of the client's own tab list. Which sessions are open is
// client state: the daemon only knows handles. A tab without a handle is a
// local draft; it becomes a session (session.new) on its first send, so an
// unused draft never creates a session file. The snapshot is the daemon's;
// everything else is local and survives reconnects.
type tab struct {
	activeHidden bool   // retain the local tab and any unsent input, but omit its card
	delegatedBy  string // known before the first subscription snapshot
	order        activeOrder
	summary      *proto.SessionInfo // unopened card; nil for transcript tabs
	pendingTitle *proto.SessionInfo // idle summary awaiting a title, independent of the watch connection
	inlineDialog
	logicalID, source, draftRoute, handoffBackend string
	handoffDraft                                  bool
	unpublishedID                                 string      // logical session created here, before its source is published
	nextBackend, nextRouteID, nextThinking        string      // next choice in this tab, independent of shared snapshots
	listTitle                                     titleSource // last known title outside a subscription
	epoch                                         uint64
	sendingOp                                     string
	operations                                    map[string]proto.OperationStatus
	awaitingOutcome                               map[string]bool                  // live sends not yet warned or settled
	latest                                        map[string]proto.OperationStatus // ordered receipts, including terminal states
	unsent                                        map[string]echo                  // local only; discarded on native acceptance
	uncertain                                     map[string]echo                  // original inputs retained for late refusals
	id                                            int                              // local, stable for the client's lifetime
	session                                       string                           // daemon handle; "" for a draft or while (re)opening
	file                                          string                           // session file; a lost handle is reopened by it
	cwd                                           string                           // execution directory
	projectCwd                                    string                           // owning project of a linked draft

	explicit      bool // independent card (session, creation or recovered input)
	treeNameClash bool // show the path for same-named worktrees
	draftThinking string
	draftSummary  *summaryPrefs
	draftNotice   *toast
	creating      bool // session.new in flight
	opening       bool // session.open in flight
	unread        bool // a run finished while unfocused
	// footer is the model panel above the footer (footer.go).
	footer footerPanel

	deferred          *deferredIntent
	historyTail       *historyTail
	historyMarkers    []historyMarker
	historyFailed     map[historyTarget]bool
	historyVersion    uint64
	hasHistoryMarkers bool
	Viewport

	snapshot                    proto.Snapshot
	ready, subscribing, sending bool
	editor                      input.Editor
	draftView                   draftView
	pendingPlugin               *request // local command to restore if disconnected
	cache                       render.TranscriptCache
	doc                         render.Document
	docWidth                    int
	// scrollbarUntil shows the transcript scrollbar after a manual scroll
	// (transcript_scrollbar.go).
	scrollbarUntil     time.Time
	thinking, expanded bool
	folds              map[string]bool
	dirty              bool

	echoes      []*echo // local display only, in submission order
	recall      int     // input-history position; -1 when not browsing
	recallDraft string

	comp            completion
	commands        []proto.Command
	commandsLoaded  bool
	commandsLoading bool
	owner           ownerState

	// assistantStats freezes the finished run's metrics on its last block.
	assistantStats map[string]string
	wasWorking     bool
	// forking: a session.fork request of version forkVersion is in flight.
	forking     bool
	forkVersion uint64
	// handoffing: a session.handoff request of version handoffVersion is in flight.
	handoffing     bool
	handoffVersion uint64
	// images are pasted attachments, referenced as [imageN] in the editor;
	// pasting counts native clipboard reads in flight, pasteGen discards
	// them after a clear (attach.go).
	images   []view.Image
	pasting  int
	pasteGen uint64
}

// saveAssistantStats records the settled run's metrics on its last
// assistant text or tool block.
func (t *tab) saveAssistantStats() {
	wk := t.meta().Working
	if wk.Active || !wk.Present || wk.LineOnly {
		return
	}
	items := t.snapshot.Items
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.Role == "user" {
			return
		}
		if (it.Role == "assistant" && strings.TrimSpace(it.Text) != "") || render.IsTool(it.Role) {
			maputil.Put(&t.assistantStats, it.ID, workingText(wk, wk.Ended, false))
			t.dirty = true
			return
		}
	}
}

// turnSettings freezes one input independently of later picker or snapshot changes.
type turnSettings struct {
	route, backend, thinking, speed string
	active                          bool
}

// echo shows a just-sent prompt until the daemon's transcript or response
// takes over.
type echo struct {
	settings    turnSettings
	firstSendAt int64  // daemon-clock sidebar position until the first input settles
	source      string // submitted session, retained for delayed receipts
	op          string // empty during setup, then identifies receipts and transcript rows
	run         string // originating turn for a mid-turn injection
	accepted    bool   // waiting for the native user item
	text, draft string
	images      []view.Image // original draft attachments, before marker compaction
	wireImages  []view.Image
	handoff     bool
}

const echoID = "mogu:local-echo"

// Only a new session's first input waits for subscription before submit.
func (t *tab) setupInput() *echo {
	if len(t.echoes) > 0 && t.echoes[0].op == "" {
		return t.echoes[0]
	}
	return nil
}

func newTab() *tab {
	t := &tab{editor: input.New(), Viewport: Viewport{follow: true}, folds: map[string]bool{}, dirty: true, recall: -1}
	t.editor.Area.Focus()
	t.editor.Area.Placeholder = editorPlaceholder
	return t
}

func (t *tab) isChild() bool {
	return t.parentID() != ""
}

func (t *tab) meta() proto.SessionMeta {
	return t.snapshot.Meta
}

// An unpublished draft has a reserved backend but no public source yet.
// Only the creating tab can use that reservation to send the first input.
func (t *tab) routeOwner() string {
	m := t.meta()
	if m.Source == "" && m.Phase == proto.PhaseLive && !m.ReadOnly && m.Session == t.session &&
		t.unpublishedID != "" && m.LogicalID == t.unpublishedID {
		return t.nextBackend
	}
	return m.Source
}

func (t *tab) nextID() string {
	if t.nextRouteID != "" {
		return t.nextRouteID
	}
	return t.snapshot.Meta.ActiveRoute
}

// draftOnly reports whether the tab has no session yet.
func (t *tab) draftOnly() bool {
	return t.logicalID == "" && t.session == "" && t.file == "" && !t.creating && !t.opening
}

// A delivery or receipt stays with its original tab, even if the handle
// is gone. Neither New nor the checkout picker may adopt it.
func (t *tab) freeDraft() bool {
	return t.draftOnly() && !t.sending && t.sendingOp == "" && len(t.echoes) == 0 &&
		len(t.unsent)+len(t.uncertain)+len(t.operations) == 0
}

// The shared New session editor doesn't own an open card.
func (t *tab) unlisted() bool { return !t.explicit && t.freeDraft() }

func (s *daemonScope) newEditor() *tab {
	return firstMatch(s.tabs, func(t *tab) bool { return t.unlisted() })
}

// Only actual composer input counts as a draft (images require [imageN] markers in the editor).
func (t *tab) hasDraft() bool {
	return strings.TrimSpace(t.editor.Value()) != ""
}

// Only an unused editor can be repurposed for an existing session.
func (t *tab) empty() bool {
	return t.unlisted() && !t.hasDraft() && len(t.images) == 0 && t.projectCwd == "" && t.draftRoute == "" && t.draftThinking == "" && t.pasting == 0 && t.pendingPlugin == nil
}

// offline reports a tab without a running backend: a draft, or a cold or failed
// session. Its pickers use models.preview and never start a backend.
func (t *tab) offline() bool {
	if t.session == "" || !t.ready {
		return true
	}
	p := t.meta().Phase
	return p == proto.PhaseCold || p == proto.PhaseFailed
}

func (t *tab) hasItems() bool { return len(t.echoes) > 0 || len(t.snapshot.Items) > 0 }

// Keep local rows out of native history, including its backing array.
func (t *tab) items() []view.Item {
	items := slices.Clip(t.snapshot.Items)
	for _, e := range t.echoes {
		items = append(items, view.Item{ID: echoID + ":" + e.op, Role: "user", Text: e.text, Images: e.wireImages})
	}
	return items
}

func (t *tab) removeEchoes(drop func(*echo) bool) {
	n := len(t.echoes)
	t.echoes = slices.DeleteFunc(t.echoes, drop)
	if len(t.echoes) != n {
		t.dirty = true
	}
}

func (t *tab) removeEcho(op string) {
	t.removeEchoes(func(e *echo) bool { return e.op == op })
}

func (t *tab) settleEcho() {
	t.removeEchoes(func(e *echo) bool {
		return e.op != "" && slices.ContainsFunc(t.snapshot.Items, func(it view.Item) bool {
			return it.Role == "user" && it.DeferredBytes == 0 && it.OperationID == e.op
		})
	})
}

// A completion range belongs to the exact draft that produced it.
func (t *tab) setDraft(text string) {
	t.comp = completion{}
	t.editor.SetValue(text)
	t.clearHandoffIfEmpty()
}

func (t *tab) clearHandoffIfEmpty() {
	if strings.TrimSpace(t.editor.Value()) != "" {
		return
	}
	t.handoffDraft = false
	if t.draftOnly() && !t.sending && !t.creating {
		t.handoffBackend = ""
	}
}

func (t *tab) restoreInput(draft string, images []view.Image, handoff bool) {
	t.clearImages()
	t.setDraft(draft)
	t.images = images
	t.handoffDraft = handoff && strings.TrimSpace(draft) != ""
}

// history lists this session's sent user messages, newest first, unique.
func (t *tab) history() []string {
	var out []string
	seen := map[string]bool{}
	for i := len(t.snapshot.Items) - 1; i >= 0; i-- {
		it := t.snapshot.Items[i]
		text := strings.TrimSpace(it.Text)
		if it.Role != "user" || text == "" || seen[text] {
			continue
		}
		seen[text] = true
		out = append(out, render.Clean(text))
	}
	return out
}

// recallStep moves through input history; it returns false when the key
// should go to the editor instead.
func (t *tab) recallStep(delta int) bool {
	h := t.history()
	browsing := t.recall >= 0 && t.recall < len(h) && t.editor.Value() == h[t.recall]
	if !browsing {
		if delta > 0 || strings.TrimSpace(t.editor.Value()) != "" || len(h) == 0 {
			t.recall = -1
			return false
		}
		t.recallDraft = t.editor.Value()
		t.recall = 0
		t.setDraft(h[0])
		return true
	}
	next := t.recall - delta // up (delta -1) goes older
	switch {
	case next >= len(h):
		return true
	case next < 0:
		t.recall = -1
		t.setDraft(t.recallDraft)
	default:
		t.recall = next
		t.setDraft(h[next])
	}
	return true
}

// Drafts and owners without a command grant complete client and plugin
// commands only, even if a previous owner had more commands.
func (t *tab) offlineCommands() []proto.Command {
	if !t.actions().Commands {
		return nil
	}
	return t.commands
}

func (s *daemonScope) idleSummary(t *tab) bool {
	r := t.summary
	_, present := s.cards[t]
	return r != nil && (s.cards == nil || present) && (t.pendingTitle == nil || t.pendingTitle == r) &&
		r.LogicalID != "" && r.LogicalID == t.logicalID && !s.hidden[t.logicalID] && !t.activeHidden && !r.Hidden &&
		t.session == "" && r.Session == "" && r.Status == proto.StatusIdle && sidebar.RunningStatus(*r) == ""
}

func (s *daemonScope) needsSummaryTitle(t *tab) bool {
	return s.idleSummary(t) && liveTitle(*t.summary) == ""
}

// Keep the daemon's title and its source together, never a copy of the
// snapshot. Prefer an indexed rename, otherwise the first known title.
type titleSource struct {
	text    string
	indexed bool
}

func (a titleSource) or(b titleSource) titleSource {
	if a.text == "" || !a.indexed && b.indexed {
		return b
	}
	return a
}

func (s *daemonScope) applyHistoryTitle(t *tab, row *proto.SessionSummary) {
	if row == nil || row.Title == "" || s.visibility(t.logicalID) != parentVisible {
		return
	}
	if t.summary == nil {
		if t.logicalID == "" || s.hidden[t.logicalID] || t.activeHidden || t.meta().Hidden || t.isChild() {
			return
		}
		if row.IndexName != "" || t.listTitle.text == "" && t.meta().Title == "" {
			t.listTitle = titleSource{summaryText(*row), row.IndexName != ""}
		}
		return
	}
	// A history page may predate handle release. Only a manual rename
	// can replace the last live title of an idle card.
	if row.Session != "" || row.Status != "" && row.Status != proto.StatusIdle ||
		!s.idleSummary(t) || row.IndexName == "" && t.summary.Title != "" {
		return
	}
	t.summary.IndexName, t.summary.NativeName, t.summary.Title = row.IndexName, row.NativeName, row.Title
	t.pendingTitle = nil
}

type titleRows map[string]*proto.SessionSummary

func (byID titleRows) add(rows []proto.SessionSummary) {
	for i := range rows {
		byID[rows[i].LogicalID] = &rows[i]
	}
}

func (s *daemonScope) hydrateTitles(tabs []*tab, rows []proto.SessionSummary) {
	if len(tabs) == 0 || len(rows) == 0 {
		return
	}
	byID := make(titleRows, len(rows))
	byID.add(rows)
	for _, t := range tabs {
		s.applyHistoryTitle(t, byID[t.logicalID])
	}
}

func (m *Model) refreshRenamedCard(id string) tea.Cmd {
	if id == "" || m.conn == nil {
		return nil
	}
	for _, t := range m.summaries {
		if t.logicalID == id && m.idleSummary(t) {
			t.pendingTitle = t.summary
			return m.requestTitles(map[string]int{id: t.id})
		}
	}
	if t := m.byLogical(id); t != nil && t.session == "" && !m.hidden[id] && !t.meta().Hidden && !t.isChild() {
		return m.requestTitles(map[string]int{id: t.id})
	}
	return nil
}

// Recents are project-scoped. Reuse those names and look up missing titles
// for other tabs and idle cards without opening a transcript.
func (m *Model) requestTabTitles() tea.Cmd {
	if m.conn == nil {
		return nil
	}
	known := make(titleRows, len(m.recent))
	for _, p := range m.groupPages {
		known.add(p.rows)
	}
	known.add(m.recent)
	// Only the refreshed workspace pages confirm current membership.
	// Fold off-page parents into the existing batched ID lookup.
	missing := m.parentLookups(true)
	if len(missing) > 0 {
		for _, row := range m.recent[:m.currentRecentPrefix()] {
			if m.visibility(row.LogicalID) == parentVisible {
				delete(missing, row.LogicalID)
			}
		}
	}
	for _, t := range m.tabs {
		id := t.logicalID
		if id == "" || m.hidden[id] || t.meta().Hidden || t.isChild() {
			continue
		}
		if row := known[id]; row != nil {
			if t.listTitle.text == "" {
				m.applyHistoryTitle(t, row)
			}
		} else if t.setupInput() == nil && m.openTitle(t).text == "" {
			missing[id] = t.id
		}
	}
	for _, t := range m.summaries {
		// Fresh pages already applied renames. Cached pages only fill gaps.
		if !m.needsSummaryTitle(t) {
			continue
		}
		if row := known[t.logicalID]; row != nil && m.visibility(t.logicalID) == parentVisible {
			m.applyHistoryTitle(t, row)
		} else if t.pendingTitle != nil {
			missing[t.logicalID] = t.id
		}
	}
	return m.requestTitles(missing)
}

func (m *Model) requestTitles(missing map[string]int) tea.Cmd {
	var cmds []tea.Cmd
	for batch := range slices.Chunk(slices.Sorted(maps.Keys(missing)), 200) {
		tabs := make(map[string]int, len(batch))
		for _, id := range batch {
			tabs[id] = missing[id]
		}
		cmds = append(cmds, m.call(request{method: proto.MethodSessionsList, version: m.historyVersion, titleTabs: tabs, listID: m.beginTitles(tabs)}, proto.SessionsListParams{LogicalIDs: batch, Indexed: true}))
	}
	return tea.Batch(cmds...)
}

func (m *Model) acceptTabTitles(r request, list proto.SessionsListResult) {
	if r.version != m.historyVersion {
		// A newer history refresh also rechecks off-page parents.
		return
	}
	m.updateSideChoices(func() {
		m.currentTitles(r.titleTabs, r.listID, list.Sessions)
		m.updateTitles(m.summaries, r.titleTabs, list)
		m.pruneResume()
		for i := range list.Sessions {
			row := &list.Sessions[i]
			id, ok := r.titleTabs[row.LogicalID]
			if !ok {
				continue
			}
			if t := m.byID(id); t != nil && t.logicalID == row.LogicalID {
				m.applyHistoryTitle(t, row)
			}
		}
	})
}
