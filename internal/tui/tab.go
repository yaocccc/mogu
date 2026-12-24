package tui

import (
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/input"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// tab is one entry of the client's own tab list. Which sessions are open is
// client state: the daemon only knows handles. A tab without a handle is a
// local draft; it becomes a session (session.new) on its first send, so an
// unused draft never creates a session file. The snapshot is the daemon's;
// everything else is local and survives reconnects.
type tab struct {
	home         bool // Home uses the local draft's project context, never a daemon session.
	activeHidden bool // retain the local tab and any unsent input, but omit its card
	order        activeOrder
	summary      *proto.SessionInfo // unopened card; nil for transcript tabs
	pendingTitle *proto.SessionInfo // original restored summary, independent of the watch connection
	cachedID     string
	reminder     bool // transient question from a closed run
	inlineDialog
	logicalID, draftRoute, handoffBackend, creationID, creationState string
	handoffDraft                                                     bool
	unpublishedID                                                    string // logical session created here, before its source is published
	pendingCreation                                                  *toast // latest unseen creation notice, shown once on activation
	nextBackend, nextRouteID, nextThinking                           string // next choice in this tab, independent of shared snapshots
	listTitle                                                        string // session-list fallback, scoped to this tab
	epoch                                                            uint64
	sendingOp                                                        string
	operations                                                       map[string]proto.OperationStatus
	latest                                                           map[string]proto.OperationStatus // ordered receipts, including terminal states
	unsent                                                           map[string]echo                  // local only; discarded on native acceptance
	uncertain                                                        map[string]echo                  // manual recovery only, separate from the active draft
	id                                                               int                              // local, stable for the client's lifetime
	session                                                          string                           // daemon handle; "" for a draft or while (re)opening
	file                                                             string                           // session file; a lost handle is reopened by it
	cwd                                                              string                           // execution directory
	projectCwd                                                       string                           // owning project of a linked draft

	explicit      bool // independent card (session, creation or recovered input)
	slashInput    bool // temporary Home command editor, never the New composer
	draftThinking string
	draftSummary  *summaryPrefs
	creating      bool // session.new in flight
	opening       bool // session.open in flight
	unread        bool // a run finished while unfocused
	// footer is the model panel above the footer (footer.go).
	footer footerPanel

	deferred       *deferredIntent
	historyTail    *historyTail
	historyMarkers []historyMarker
	historyFailed  map[historyTarget]bool
	historyVersion uint64
	Viewport
	transcriptProjection

	snapshot                    proto.Snapshot
	ready, subscribing, sending bool
	editor                      input.Editor
	draftView                   draftView
	pendingPlugin               *request // local command to restore if disconnected
	cache                       render.LiveTranscript
	doc                         render.Document
	docWidth                    int
	queueHeight                 int // transient rows after the document, before the inline dialog
	dashOffset                  int // dashboard scroll (dashboard.go)
	// scrollbarUntil shows the transcript scrollbar after a manual scroll
	// (transcript_scrollbar.go).
	scrollbarUntil     time.Time
	thinking, expanded bool
	folds              map[string]bool
	dirty, patched     bool // non-patch edits override any pending patch prefix
	// inspectIDs caches tool positions by ID; inspectFrame/inspectBottom
	// cache the result frame under the inspector button (inspector.go).
	inspectIDs    map[string]int
	inspectFrame  *render.Block
	inspectBottom int

	echo        *echo // local copy of a prompt awaiting the daemon
	recall      int   // input-history position; -1 when not browsing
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
	if wk.Active || !wk.Present {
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
}

// echo shows a just-sent prompt until the daemon's transcript or response
// takes over. Only user items at or after from can settle it.
type echo struct {
	settings    turnSettings
	source      string // submitted session, retained for delayed queue cancellations
	acceptedOp  string // accepted next input waiting for its native user item
	text, draft string
	from        int          // absolute transcript end when sent, -1 during setup
	images      []view.Image // attachments, numbered as in draft
	handoff     bool
}

const echoID = "mogu:local-echo"

func newTab() *tab {
	t := &tab{editor: input.New(), Viewport: Viewport{follow: true}, folds: map[string]bool{}, dirty: true, recall: -1}
	t.editor.Area.Focus()
	t.editor.Area.Placeholder = editorPlaceholder
	return t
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
	return t.logicalID == "" && t.creationID == "" && t.session == "" && t.file == "" && !t.creating && !t.opening
}

// A delivery or receipt stays with its original tab, even if the handle
// is gone. Neither New nor the checkout picker may adopt it.
func (t *tab) freeDraft() bool {
	return t.draftOnly() && !t.sending && t.sendingOp == "" && t.echo == nil &&
		len(t.unsent)+len(t.uncertain)+len(t.operations) == 0
}

// New and the temporary Home command input don't own an open card.
func (t *tab) unlisted() bool { return !t.explicit && t.freeDraft() }

func (s *daemonScope) newEditor() *tab {
	return firstMatch(s.tabs, func(t *tab) bool { return t.unlisted() && !t.slashInput })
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

func (t *tab) needsLayout() bool { return t.dirty || t.patched }

func (t *tab) hasItems() bool { return t.echo != nil || len(t.snapshot.Items) > 0 }

// items returns the transcript plus the pending local echo.
func (t *tab) items() []view.Item {
	if t.echo == nil {
		return t.snapshot.Items
	}
	return slices.Concat(t.snapshot.Items, []view.Item{{ID: echoID, Role: "user", Text: t.echo.text, Images: t.echo.images}})
}

// settleEcho drops the echo once the daemon shows the same message.
func (t *tab) settleEcho() {
	if t.echo != nil && t.echoDelivered() {
		t.echo = nil
		t.dirty = true
	}
}

func (t *tab) echoDelivered() bool {
	e, base := t.echo, t.snapshot.ItemBase
	if e.from < 0 {
		return false
	}
	// A window reset alone cannot confirm an unacknowledged prompt.
	if base > e.from && e.acceptedOp != "" {
		return true
	}
	// Older pages and resubscriptions keep absolute indices below from. An
	// accepted first message settles on any user item, as the backend may reformat it.
	start := min(max(0, e.from-base), len(t.snapshot.Items))
	return slices.ContainsFunc(t.snapshot.Items[start:], func(it view.Item) bool {
		return it.Role == "user" && (e.from == 0 && e.acceptedOp != "" ||
			it.DeferredBytes == 0 && strings.TrimSpace(it.Text) == e.text && slices.Equal(it.Images, e.images))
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
	t.restoreDraft(draft, images)
	if handoff && strings.TrimSpace(draft) != "" {
		t.handoffDraft = true
	}
}

// restoreDraft puts a failed prompt and its images back without discarding
// newer typing; the newer text's markers are renumbered after them.
func (t *tab) restoreDraft(draft string, images []view.Image) {
	cur := t.editor.Value()
	switch {
	case strings.TrimSpace(draft) == "":
	case cur == draft && len(t.images) == 0:
		t.images = images
	case cur == draft && sameImages(cur, t.images, images):
		// Already restored (or never cleared): nothing to add.
	case strings.TrimSpace(cur) == "":
		t.setDraft(draft)
		t.images = images
	default:
		cur = shiftImages(cur, len(t.images), len(images))
		t.images = append(append([]view.Image(nil), images...), t.images...)
		t.setDraft(draft + "\n\n" + cur)
	}
}

// sameImages reports whether text over current refers to the same images,
// in order, as the draft's images do.
func sameImages(text string, current, images []view.Image) bool {
	_, a := referencedImages(text, current)
	_, b := referencedImages(text, images)
	return slices.Equal(a, b)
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

func (s *daemonScope) needsSummaryTitle(t *tab) bool {
	r := t.summary
	_, present := s.cards[t]
	return r != nil && (s.cards == nil || present) && (t.pendingTitle == nil || t.pendingTitle == r) &&
		r.LogicalID != "" && r.LogicalID == t.logicalID && t.cachedID == t.logicalID &&
		s.closedLive[historyKey(t.logicalID, "")] == "" && !s.hidden[t.logicalID] && !t.activeHidden && !r.Hidden &&
		t.session == "" && r.Session == "" && r.Status == proto.StatusIdle && runningStatus(*r) == "" && liveTitle(*r) == ""
}

// Recents are project-scoped. Reuse those names and look up missing titles
// for other tabs and restored idle cards without opening a transcript.
func (m *Model) requestTabTitles() tea.Cmd {
	if m.conn == nil {
		return nil
	}
	known := map[string]string{}
	for _, row := range m.recent {
		known[row.LogicalID] = summaryText(row)
	}
	var missing []*tab
	for _, t := range m.tabs {
		id := t.logicalID
		if id == "" || m.hidden[id] || t.meta().Hidden {
			continue
		}
		if name := known[id]; name != "" {
			t.listTitle = name
		} else if m.openTitle(t) == "" {
			missing = append(missing, t)
		}
	}
	for _, t := range m.summaries {
		if !m.needsSummaryTitle(t) {
			continue
		}
		if name := known[t.logicalID]; name != "" {
			t.summary.Title = name
			t.pendingTitle = nil
		} else if t.pendingTitle != nil {
			missing = append(missing, t)
		}
	}
	var cmds []tea.Cmd
	for batch := range slices.Chunk(missing, 200) {
		tabs := make(map[string]int, len(batch))
		for _, t := range batch {
			tabs[t.logicalID] = t.id
		}
		cmds = append(cmds, m.call(request{method: proto.MethodSessionsList, version: m.historyVersion, titleTabs: tabs}, activeQuery(tabs)))
	}
	return tea.Batch(cmds...)
}

func (m *Model) acceptTabTitles(r request, list proto.SessionsListResult) {
	if r.version != m.historyVersion {
		return
	}
	m.updateTitles(m.summaries, r.titleTabs, list)
	for _, row := range list.Sessions {
		id, ok := r.titleTabs[row.LogicalID]
		if !ok || m.hidden[row.LogicalID] {
			continue
		}
		if t := m.byID(id); t != nil && t.logicalID == row.LogicalID && !t.meta().Hidden {
			if text := summaryText(row); text != "" {
				t.listTitle = text
			}
		}
	}
}
