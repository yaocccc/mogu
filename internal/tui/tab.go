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
	inlineDialog
	logicalID, draftRoute, creationID, creationState string
	pendingCreation                                  *toast // latest unseen creation notice, shown once on activation
	localRoute, localThinking                        string // next choice in this tab, independent of shared snapshots
	switchOp, oldSession                             string // first delivery awaiting a receipt, previous subscription
	listTitle                                        string // session-list fallback, scoped to this tab
	epoch                                            uint64
	sendingOp                                        string
	operations                                       map[string]proto.OperationStatus
	latest                                           map[string]proto.OperationStatus // ordered receipts, including terminal states
	unsent                                           map[string]echo                  // local only; discarded on native acceptance
	uncertain                                        map[string]echo                  // manual recovery only, separate from the active draft
	id                                               int                              // local, stable for the client's lifetime
	session                                          string                           // daemon handle; "" for a draft or while (re)opening
	file                                             string                           // session file; a lost handle is reopened by it
	cwd                                              string                           // project directory
	// explicit: listed in the sidebar while still a draft (New session);
	// the startup draft stays unlisted, like pi-goui.
	explicit bool
	staged   staged // model/thinking chosen offline, applied on first send
	creating bool   // session.new in flight
	opening  bool   // session.open in flight
	unread   bool   // a run finished while unfocused
	// preview caches models.preview{file} for a cold session.
	preview *proto.ModelsPreviewResult
	// footer is the model panel above the footer (footer.go).
	footer footerPanel

	deferred          *deferredIntent
	historyTail       *historyTail
	hasHistoryMarkers bool
	historyMarkers    []historyMarker
	historyFailed     map[historyTarget]bool
	historyVersion    uint64
	historyPadding    int
	historyAnchor     *historyAnchor

	snapshot                    proto.Snapshot
	ready, subscribing, sending bool
	editor                      input.Editor
	pendingPlugin               *request // local command to restore if disconnected
	cache                       render.LiveTranscript
	patchPrefix                 int // reusable plain items, shortened by each pending patch
	doc                         render.Document
	docWidth, offset            int
	queueHeight                 int // transient rows after the document, before the inline dialog
	dashOffset                  int // dashboard scroll (dashboard.go)
	// scrollbarUntil shows the transcript scrollbar after a manual scroll
	// (transcript_scrollbar.go).
	scrollbarUntil             time.Time
	follow, thinking, expanded bool
	folds                      map[string]bool
	dirty, patched             bool // non-patch edits override any pending patch prefix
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
	phase           proto.Phase

	// assistantStats freezes the finished run's metrics on its last block,
	// like pi-goui ("助手 · ↓6 · 0s").
	assistantStats map[string]string
	wasWorking     bool
	todoScroll     int  // first visible step, local to this tab
	todoFocus      int  // last running step's index, for auto-follow
	todoRows       int  // previous list height; zero forces following on open
	todoReview     bool // explicitly reopened a completed plan during its grace period
	todosExpanded  bool // this tab's disclosure preference; new tabs start collapsed
	// pi-goui's completed-plan expiry: planKey is the plan last seen,
	// planGen discards ticks scheduled for an older plan.
	planKey    string
	planHidden bool
	planGen    uint64
	planOpen   bool // the last seen plan still had unfinished steps
	// todoSrc caches the decoded generic "todos" view (todos_view.go).
	todoSrc     []proto.ExtensionView
	todoSteps   []view.PlanStep
	todoGeneric bool
	// forking: a session.fork request of version forkVersion is in flight.
	forking     bool
	forkVersion uint64
	// images are pasted attachments, referenced as [imageN] in the editor;
	// pasting counts native clipboard reads in flight, pasteGen discards
	// them after a clear (attach.go).
	images   []view.Image
	pasting  int
	pasteGen uint64
}

// planExpiry is how long a fully completed plan stays visible.
var planExpiry = 5 * time.Second

type planExpired struct {
	tab int
	gen uint64
}

// Leaving a session ends its brief completion summary.
func (t *tab) hideDonePlan() {
	if t.planKey != "" && !t.planOpen && !t.planHidden {
		t.planHidden, t.todoReview = true, false
		t.planGen++
	}
}

// Identical refreshes must not restart the expiry.
func planKey(plan []view.PlanStep) string {
	var b strings.Builder
	for _, s := range plan {
		b.WriteString(s.ID + "\x00" + s.Goal + "\x00" + s.Status + "\x01")
	}
	return b.String()
}

// syncPlan hides a fully completed plan five seconds after it completes.
// Only a completion watched on the active tab (live) gets that summary; a
// plan that is already done when it first arrives, or that finishes in the
// background, stays hidden. Unchanged plans keep their timer; the todo
// scroll and the disclosure state are left alone.
func (t *tab) syncPlan(live bool) tea.Cmd {
	plan, _ := t.todoPlan()
	key := planKey(plan)
	if key == t.planKey {
		return nil
	}
	wasOpen := t.planOpen
	t.planKey, t.planHidden, t.todoReview = key, false, false
	done := render.TodoComplete(plan)
	t.planOpen = len(plan) > 0 && !done
	t.planGen++
	if !done {
		return nil
	}
	t.todoRows = 0
	if !live || !wasOpen {
		t.planHidden = true
		return nil
	}
	gen, id := t.planGen, t.id
	return tea.Tick(planExpiry, func(time.Time) tea.Msg { return planExpired{id, gen} })
}

// saveAssistantStats records the settled run's metrics on its last
// assistant text or tool block (pi-goui working_line.go).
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

// echo shows a just-sent prompt until the daemon's transcript or response
// takes over. Only user items at or after from can settle it.
type echo struct {
	source      string // submitted session, retained for delayed queue cancellations
	acceptedOp  string // accepted next input waiting for its native user item
	text, draft string
	from        int          // absolute transcript end when sent; later items are new
	images      []view.Image // attachments, numbered as in draft
}

const echoID = "mogu:local-echo"

func newTab() *tab {
	t := &tab{editor: input.New(), follow: true, folds: map[string]bool{}, dirty: true, recall: -1}
	t.editor.Area.Focus()
	t.editor.Area.Placeholder = editorPlaceholder
	return t
}

func (t *tab) meta() proto.SessionMeta {
	m := t.snapshot.Meta
	if t.localRoute != "" {
		m.SelectedRoute, m.SelectedThinking = t.localRoute, t.localThinking
	}
	return m
}

// draftOnly: no session exists for this tab yet (pi-goui's draftOnly).
func (t *tab) draftOnly() bool {
	return t.logicalID == "" && t.creationID == "" && t.session == "" && t.file == "" && !t.creating && !t.opening
}

// unlisted is the startup draft: hidden from the open cards until the user
// asks for a New session or sends from it.
func (t *tab) unlisted() bool { return !t.explicit && t.draftOnly() }

// empty reports a draft nobody has typed into; opening a recent session
// reuses it instead of adding a tab (pi-goui's openRecent).
func (t *tab) empty() bool {
	return t.unlisted() && t.editor.Value() == "" && t.staged.empty() && t.draftRoute == "" && len(t.images) == 0 && !t.sending && t.pasting == 0
}

// offline reports a tab without a running Pi: a draft, or a cold or failed
// session. Its pickers use models.preview and never start Pi.
func (t *tab) offline() bool {
	if t.session == "" || !t.ready {
		return true
	}
	p := t.meta().Phase
	return p == proto.PhaseCold || p == proto.PhaseFailed
}

// staged holds settings chosen while offline (pi-goui draft_settings.go).
type staged struct {
	model    view.ModelInfo
	thinking string
}

func (s staged) empty() bool { return s.model.ID == "" && s.thinking == "" }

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
	// The window moved past the send point: the message is no longer at its end.
	if base > e.from {
		return true
	}
	// Older pages and resubscriptions keep absolute indices below from. An
	// accepted first message settles on any user item, as Codex may reformat it.
	return slices.ContainsFunc(t.snapshot.Items[min(e.from-base, len(t.snapshot.Items)):], func(it view.Item) bool {
		return it.Role == "user" && (strings.TrimSpace(it.Text) == e.text || e.from == 0 && e.acceptedOp != "")
	})
}

// A completion range belongs to the exact draft that produced it.
func (t *tab) setDraft(text string) {
	t.comp = completion{}
	t.editor.SetValue(text)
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

// offlineCommands are Pi's commands, only while Pi runs: drafts and cold
// sessions complete built-ins and daemon plugins only.
func (t *tab) offlineCommands() []proto.Command {
	if t.offline() {
		return nil
	}
	return t.commands
}

// Recent rows are project-scoped. Hydrate only the other open tabs that
// have neither an explicit name nor a usable live title, without opening them.
func (m *Model) requestTabTitles() tea.Cmd {
	if !m.logical || m.conn == nil {
		return nil
	}
	known := map[string]string{}
	for _, row := range m.recent {
		known[row.LogicalID] = summaryText(row)
	}
	var cmds []tea.Cmd
	var ids []string
	tabs := map[string]int{}
	flush := func() {
		if len(ids) == 0 {
			return
		}
		cmds = append(cmds, m.call(request{method: proto.MethodSessionsList, version: m.historyVersion, titleTabs: tabs}, proto.SessionsListParams{LogicalIDs: ids, Indexed: true}))
		ids, tabs = nil, map[string]int{}
	}
	for _, t := range m.tabs {
		id := t.logicalID
		if id == "" || m.hidden[id] || t.meta().Hidden {
			continue
		}
		if name := known[id]; name != "" {
			t.listTitle = name
			continue
		}
		if m.openTitle(t) != "" {
			continue
		}
		ids = append(ids, id)
		tabs[id] = t.id
		if len(ids) == 200 {
			flush()
		}
	}
	flush()
	return tea.Batch(cmds...)
}

func (m *Model) acceptTabTitles(r request, rows []proto.SessionSummary) {
	if r.version != m.historyVersion {
		return
	}
	for _, row := range rows {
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
