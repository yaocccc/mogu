package daemon

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func (h *handle) apply(batch []rpc.Event) {
	records := make([]session.ActorRecord, 0, len(batch))
	var failure error
	changed, settled := false, false
	now := time.Now()
	var applied int
	var refresh bool
	project := func(working *session.WorkingState) {
		if applied == len(records) {
			return
		}
		requested, _ := h.state.ApplyActorRecords(records[applied:], working, now, nil)
		refresh = refresh || requested
		applied = len(records)
	}
	// Check the card and run before another record can replace either.
	projectThroughReport := func() { project(&h.working) }
	for _, ev := range batch {
		if diagnostic := ev.FrameDiagnostic(); diagnostic != "" {
			h.rev++ // A missing event may have overtaken an in-flight snapshot.
			h.piHistoryGap = true
			h.emit(proto.EventSessionNotify, proto.Notify{Session: h.id, Level: "warning", Message: diagnostic + "; skipped a frame, displayed history may be incomplete"})
			continue
		}
		if ev.Err != nil {
			failure = ev.Err
			continue
		}
		raw := ev.Data
		e, record, ok := pirpc.DecodeActorEvent(raw)
		if !ok {
			continue
		}
		// Once the call returned a background receipt, only versioned snapshots
		// can update its display, usage or live recording grants.
		if r := e.ToolReport; r != nil && !r.Start && h.toolUpdates[r.ToolID] != nil {
			continue
		}
		if e.InvalidateHistory {
			// Settling requests a refresh; it doesn't confirm the branch.
			h.piHistoryGap = true
		}
		if !e.UI {
			h.rev++
		} // overtakes snapshot queries started before this event
		if e.RunStarted || e.Settled {
			h.childReports.names = nil // abandon calls missing an end, not their recording grants
		}
		if e.ToolResultID != "" && h.toolUpdates[e.ToolResultID] != nil {
			// Keep the native result and its ordinal, but don't replay the
			// receipt into working usage, possibly in a different run.
			projectThroughReport()
			records = append(records, record)
			project(nil)
		} else {
			records = append(records, record)
			if r := e.ToolReport; r != nil {
				h.observeToolReport(r, projectThroughReport)
			}
		}
		h.contextStatsEvent(e)
		if n := h.routes.notice; n != nil {
			n.observePi(e, raw)
		}
		switch {
		case e.UI:
			h.uiRequest(raw, now)
		case e.RetryStarted, e.RunStarted:
			if e.RunStarted {
				h.separateStartedInput()
			}
			h.routes.piRunFailed = false
			h.clearPiSettlement()
			if e.RunStarted {
				h.pendingRun = false
				h.modified = now.UnixMilli()
			}
		case e.Settled:
			h.dropDirectDialogs()
			h.ambiguousDirectIDs = nil
			h.pendingRun = false
			h.settled++
			h.clearPiSettlement()
			if h.client != nil && (h.routes.hasWork() || h.routes.notice != nil) {
				h.routes.piSettlement = &piSettlement{client: h.client, failed: h.routes.piRunFailed || e.RunFailed}
			}
			changed = true
			settled = true
		case e.MetadataChanged:
			changed = true
		}
		// A failed attempt pauses the live view, not the durable queue:
		// an explicit native retry may recover before settlement. Never
		// clear an independent pause (e.g. abort) when starting a retry.
		if e.RunFailed {
			h.routes.piRunFailed = true
		}
		if e.Settled && h.routes.piRunFailed && h.routes.hasWork() {
			h.routes.paused = true
		}
		if e.ErrorMessage != "" {
			h.emit(proto.EventSessionNotify, proto.Notify{Session: h.id, Level: "error", Message: e.ErrorMessage})
		}
	}
	var change session.ItemChange
	if applied == 0 {
		var owned []view.Item
		if !h.snapshotShared {
			owned = h.snapshot.Items
		}
		refresh, change = h.state.ApplyActorRecords(records, &h.working, now, owned)
	} else if applied < len(records) {
		projectThroughReport() // a suffix delta cannot describe the whole batch
	}
	if settled && failure == nil {
		h.checkPiSettlement()
	}
	if len(records) > 0 {
		h.touch()
		if changed {
			h.modified = now.UnixMilli()
		}
		h.publishAfter(change)
	}
	if failure != nil {
		h.failed(failure)
		return
	}
	if refresh {
		h.requestRefresh(nil)
	}
	if settled {
		h.requestGit() // a run may have changed the work tree
	}
	if changed {
		h.s.changed()
	}
}

// Revoke only this writer's pending approvals. A delayed abort reply
// must not revoke a later occurrence that reused the same native ID.
func (h *handle) dropDirectDialogs() {
	if len(h.directDialogIDs) != 0 {
		h.dialogs = slices.DeleteFunc(h.dialogs, func(d proto.Dialog) bool { return h.directDialogIDs[d.ID] != "" })
		h.directDialogIDs = nil
	}
}

func (h *handle) uiRequest(raw json.RawMessage, now time.Time) {
	u := pirpc.DecodeUI(raw, now)
	if u.HasFastSaved && h.speed != nil {
		h.speed.Saved(u.FastSaved)
	}
	switch {
	case u.Snapshot != nil:
		h.updateBackgroundTool(u.Snapshot)
	case u.Dialog != nil:
		d := u.Dialog
		if h.ambiguousDirectIDs[d.ID] != "" {
			return
		}
		for token, nativeID := range h.directDialogIDs {
			if nativeID == d.ID {
				// Neither request can safely be answered by native ID. Withdraw
				// the public grant in this batch and fence further occurrences.
				maputil.Put(&h.ambiguousDirectIDs, nativeID, token)
				delete(h.directDialogIDs, token)
				h.dialogs = slices.DeleteFunc(h.dialogs, func(d proto.Dialog) bool { return d.ID == token })
				return
			}
		}
		nativeID := d.ID
		d.ID = rand.Text()
		maputil.Put(&h.directDialogIDs, d.ID, nativeID)
		d.Raw = pirpc.DialogDisplay(d.Raw)
		// Even opening an unselected history for commands binds a writer.
		d.BindingEpoch = h.routes.epoch
		h.dialogs = append(h.dialogs, *d)
		h.notifyDialog(d, "", "")
		h.notifySubmitter(h.routes.sending)
	case u.Status != nil:
		if h.statuses == nil {
			h.statuses = map[string]string{}
		}
		if u.Status.Text == "" {
			delete(h.statuses, u.Status.Key)
		} else {
			h.statuses[u.Status.Key] = u.Status.Text
		}
	case u.Widget != nil:
		w := *u.Widget
		i := slices.IndexFunc(h.widgets, func(v proto.Widget) bool { return v.Key == w.Key })
		if w.Lines == nil {
			if i >= 0 {
				h.widgets = slices.Delete(h.widgets, i, i+1)
			}
		} else if i < 0 {
			h.widgets = append(h.widgets, w)
		} else {
			h.widgets[i] = w
		}
	case u.Notice != nil:
		u.Notice.Session = h.id
		h.emit(proto.EventSessionNotify, *u.Notice)
	case u.Editor != nil:
		u.Editor.Session = h.id
		h.emit(proto.EventSessionEditor, *u.Editor)
	}
}
func titleOf(s *session.State) string {
	if strings.TrimSpace(s.Name) != "" {
		return s.Name
	}
	return defaultTitle(session.DisplayName(*s))
}

func defaultTitle(text string) string {
	var chars [100]rune
	n := 0
	space := false
	for _, r := range text {
		if unicode.IsSpace(r) {
			space = n > 0
			continue
		}
		if space && n < len(chars) {
			chars[n] = ' '
			n++
			space = false
		}
		if n == len(chars) {
			chars[n-1] = '…'
			break
		}
		chars[n] = r
		n++
	}
	if n == 0 {
		return "New session"
	}
	return string(chars[:n])
}
func (h *handle) meta() proto.SessionMeta {
	s := &h.state
	turnCompact := h.routes.compact != nil && !h.routes.compact.inPlace
	routeBusy := h.routes.stopping || h.routes.sending != nil || len(h.routes.turns) != 0 || turnCompact
	if p := h.routes.piSettlement; p.stopped() && p.retainedQueue {
		// Only the display can discount turns still awaiting independent idle proof.
		routeBusy = h.routes.sending != nil || turnCompact
	}
	status := proto.StatusIdle
	switch {
	case len(h.dialogs) > 0:
		status = proto.StatusWaiting
	case s.Busy || h.pendingRun || s.Compacting || routeBusy:
		status = proto.StatusWorking
	case h.phase == proto.PhaseFailed:
		status = proto.StatusError
	}
	sw, intents := h.routePresentation()
	m := proto.SessionMeta{SwitchState: sw, Intents: intents,
		PendingOperations: h.routes.pending, QueuedPreviews: h.queuedPreviews(), QueuePaused: h.routes.paused || h.routes.piRunFailed && routeBusy,
		SessionInfo: proto.SessionInfo{SelectedRoute: h.routes.selected, SelectedThinking: h.routes.thinking, SelectionVersion: h.routes.version, ActiveRoute: h.routes.active, BindingEpoch: h.routes.epoch,
			Session: h.id, NativeID: s.ID, File: h.file, Cwd: s.Cwd,
			Hidden: h.hidden, LogicalID: h.logicalID, ParentLogicalID: h.parentID, Source: h.source, Availability: h.availability,
			Name: s.Name, Title: titleOf(s), Phase: h.phase, Status: status,
			Modified: h.modified, ReadOnly: h.usesController() && (!h.presentationWriterAvailable() || !h.ownerAvailable()), Error: h.failure,
		},
		Busy: s.Busy || h.pendingRun || routeBusy, Compacting: s.Compacting || turnCompact,
		Model: s.Model, Stats: s.Stats, Thinking: s.Thinking, Speed: h.effectiveSpeed(),
		Steering: slices.Clone(s.Steering), FollowUp: slices.Clone(s.FollowUp),
		Working: h.working.View(), MessageCount: s.MessageCount,
		Dialogs: slices.Clone(h.dialogs), Statuses: maps.Clone(h.statuses), Widgets: slices.Clone(h.widgets),
		Git: h.git, // replaced on change, never mutated
	}
	h.routes.live.project(&m)
	if f := h.routes.live.frame; f != nil && f.Title != "" && strings.TrimSpace(s.Name) == "" {
		prefix := *s
		prefix.Items = s.Items[:h.routes.stableN]
		if session.DisplayName(prefix) == "" {
			m.Title = defaultTitle(f.Title)
		}
	}
	if w := m.Working; w.Active && !w.Started.IsZero() {
		m.WorkingStartedAt = w.Started.UnixMilli()
	}
	for _, q := range h.routes.questions {
		m.Dialogs = append(m.Dialogs, q.view)
	}
	// A failed first delivery can leave the original creator with only
	// acknowledgement rights, even while an observer retains the handle.
	if h.creation != nil && h.phase == proto.PhaseCold && h.routes.unresolved() {
		m.ReadOnly, m.Intents = true, nil
	}
	m.Actions = h.sessionActions(m)
	m.NativeDelete, m.DeleteAll = h.nativeDeleteHint(m.File)
	return m
}
func sameNonText(a, b *view.Item) bool {
	return a.DeferredBytes == b.DeferredBytes && a.ToolSummary == b.ToolSummary && a.ToolHint == b.ToolHint &&
		(a.Display == b.Display || reflect.DeepEqual(a.Display, b.Display)) &&
		a.Source == b.Source && a.ID == b.ID && a.Role == b.Role && a.ToolID == b.ToolID && a.ToolName == b.ToolName &&
		a.MessageIndex == b.MessageIndex && a.EstimatedTokens == b.EstimatedTokens &&
		a.Running == b.Running && a.HasResult == b.HasResult && a.Error == b.Error &&
		bytes.Equal(a.Arguments, b.Arguments) && bytes.Equal(a.Details, b.Details) && slices.Equal(a.Images, b.Images) &&
		(a.Compaction == b.Compaction || a.Compaction != nil && b.Compaction != nil && *a.Compaction == *b.Compaction)
}

// A retained snapshot pins this version until the next copy-on-write.
func (h *handle) captureSnapshot() proto.Snapshot {
	h.snapshotShared = true
	return h.snapshot
}

func (h *handle) publish() { h.publishAfter(session.ItemChange{}) }

// A stream update can identify an unchanged prefix of the previous state.
// Check its identity against the last publication before skipping those items.
func (h *handle) publishAfter(change session.ItemChange) {
	// Either queue_update or the refresh after clear_queue can project the
	// empty queue first. Remember the stopped run across that transition.
	if p := h.routes.piSettlement; p.stopped() {
		if len(h.state.Steering)+len(h.state.FollowUp) > 0 {
			p.retainedQueue = true
		} else if p.retainedQueue && len(h.snapshot.Meta.Steering)+len(h.snapshot.Meta.FollowUp) > 0 {
			p.delay = 0
			h.checkPiSettlement()
		}
	}
	busy := h.busy()
	wasBusy := h.routes.wasBusy
	h.routes.wasBusy = busy
	if wasBusy && !busy && !h.routes.paused && !h.routes.inFlight() && len(h.routes.queue) > 0 {
		if h.client != nil && h.routes.piSettlement == nil {
			h.routes.piSettlement = &piSettlement{client: h.client, queueOnly: true}
			h.checkPiSettlement()
		}
		if h.routes.writer != nil && h.routes.settle == nil {
			h.beginRouteSettlement(h.routes.writer, "", true)
		}
	}
	// A pure tail delta cannot contain a UI request or replace an old receipt.
	if change.Previous == nil && change.Text == "" && change.Thinking == "" && change.Unchanged == nil {
		h.projectBackgroundTools()
	}
	refresh := h.refreshToolProjection()
	old := &h.snapshot
	m := h.meta()
	p := proto.Patch{Session: h.id, Revision: old.Revision + 1}
	if !reflect.DeepEqual(&old.Meta, &m) {
		p.Meta = &m
	}
	next := nonNilJSONSlice(h.state.Items)
	if len(next) == 0 || len(old.Items) == 0 || &old.Items[0] != &next[0] {
		h.snapshotShared = false
	}
	if change.Previous != nil {
		diffItem(&p, len(change.Unchanged), change.Previous, next)
	} else if change.Text != "" || change.Thinking != "" {
		last := len(next) - 1
		p.Deltas = []proto.ItemDelta{{Index: last, ID: next[last].ID, Text: change.Text, Thinking: change.Thinking}}
	} else {
		diffItems(&p, old.Items, next, change.Unchanged)
	}
	if p.Items == nil && len(p.Deltas) == 0 && p.Meta == nil && !refresh {
		h.snapshot.Items = next
		return
	}
	h.advanceItemSizes(p, len(old.Items), next)
	infoChanged := old.Meta.SessionInfo != m.SessionInfo
	h.snapshot = proto.Snapshot{Revision: p.Revision, Meta: m, Items: next}
	if infoChanged {
		h.s.update(h, m.SessionInfo)
	}
	h.emitProjectedPatch(p, refresh)
}

// Both projections are immutable. Emit append-only deltas up to the
// first replacement, then share the remaining suffix with the snapshot.
func diffItems(p *proto.Patch, old, next, unchanged []view.Item) {
	common := min(len(old), len(next))
	start := 0
	if common > 0 && &old[0] == &next[0] {
		start = common
	} else if len(unchanged) > 0 && len(unchanged) <= common && &old[0] == &unchanged[0] {
		start = len(unchanged)
	}
	for i := start; i < common; i++ {
		diffItem(p, i, &old[i], next)
		if p.Items != nil {
			return
		}
	}
	if common < len(old) || common < len(next) {
		p.Items = &proto.ItemsPatch{Start: common, Items: next[common:]}
	}
}

func diffItem(p *proto.Patch, i int, a *view.Item, next []view.Item) {
	b := &next[i]
	if !sameNonText(a, b) || !strings.HasPrefix(b.Text, a.Text) || !strings.HasPrefix(b.Thinking, a.Thinking) {
		p.Items = &proto.ItemsPatch{Start: i, Items: next[i:]}
	} else if len(a.Text) != len(b.Text) || len(a.Thinking) != len(b.Thinking) {
		p.Deltas = append(p.Deltas, proto.ItemDelta{Index: i, ID: b.ID, Text: b.Text[len(a.Text):], Thinking: b.Thinking[len(a.Thinking):]})
	}
}

// nonNilJSONSlice is for wire and state-file fields that require [] instead of null.
// Preserve the original backing array for immutable projections.
func nonNilJSONSlice[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}
