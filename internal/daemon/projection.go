package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func (h *handle) apply(batch []rpc.Event) {
	var records []json.RawMessage
	var failure error
	changed, settled := false, false
	now := time.Now()
	for _, ev := range batch {
		if errors.Is(ev.Err, rpc.ErrFrameTooLarge) {
			h.rev++ // A missing event may have overtaken an in-flight snapshot.
			h.emit(proto.EventSessionNotify, proto.Notify{Session: h.id, Level: "warning", Message: rpc.ErrFrameTooLarge.Error() + "; skipped a frame, displayed history may be incomplete"})
			continue
		}
		if ev.Err != nil {
			failure = ev.Err
			continue
		}
		raw := ev.Data
		e, ok := pirpc.DecodeEvent(raw)
		if !ok {
			continue
		}
		if !e.UI {
			h.rev++
		} // overtakes snapshot queries started before this event
		if r := e.WorkerReport; r != nil {
			h.observeWorkerReports(r.ToolID, r.Details)
		}
		h.contextStatsEvent(e)
		if n := h.routes.notice; n != nil {
			n.observePi(e, raw)
		}
		switch {
		case e.UI:
			h.uiRequest(raw, now)
		case e.RetryStarted:
			h.routes.piRunFailed = false
			h.clearPiSettlement()
		case e.RunStarted:
			h.routes.piRunFailed = false
			h.clearPiSettlement()
			h.pendingRun = false
			h.modified = now.UnixMilli()
		case e.Settled:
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
		// The native stop reason is authoritative; the error description is
		// optional. A queued next may also depend on an old client's Pi run.
		if e.RunFailed {
			h.routes.piRunFailed = true
		}
		if e.RunFailed && h.routes.hasWork() {
			h.routes.paused = true
		}
		if e.ErrorMessage != "" {
			h.emit(proto.EventSessionNotify, proto.Notify{Session: h.id, Level: "error", Message: e.ErrorMessage})
		}
		records = append(records, raw)
		h.working.Apply(raw, now)
	}
	refresh := h.state.ApplyBatch(records)
	if settled && failure == nil {
		h.checkPiSettlement()
	}
	if len(records) > 0 {
		h.touch()
		if changed {
			h.modified = now.UnixMilli()
		}
		h.publish()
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
func (h *handle) uiRequest(raw json.RawMessage, now time.Time) {
	u := pirpc.DecodeUI(raw, now)
	if u.HasFastSaved {
		h.fastSaved(u.FastSaved)
	}
	switch {
	case u.Dialog != nil:
		if !slices.ContainsFunc(h.dialogs, func(d proto.Dialog) bool { return d.ID == u.Dialog.ID }) {
			if h.routes.selected != "" {
				u.Dialog.BindingEpoch = h.routes.epoch
			}
			h.dialogs = append(h.dialogs, *u.Dialog)
			h.notifyDialog(u.Dialog, "", "")
			h.notifySubmitter(h.routes.sending)
		}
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
	var chars [100]rune
	n := 0
	space := false
	for _, r := range session.DisplayName(*s) {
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
	routeBusy := h.routes.inFlight()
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
		PendingOperations: h.routes.pending, QueuedPreviews: h.queuedPreviews(), QueuePaused: h.routes.paused,
		SessionInfo: proto.SessionInfo{SelectedRoute: h.routes.selected, SelectedThinking: h.routes.thinking, SelectionVersion: h.routes.version, ActiveRoute: h.routes.active, BindingEpoch: h.routes.epoch,
			Session: h.id, NativeID: s.ID, File: h.file, Cwd: s.Cwd,
			Hidden: h.hidden, LogicalID: h.logicalID, ParentLogicalID: h.parentID, Source: h.source, Availability: h.availability,
			Name: s.Name, Title: titleOf(s), Phase: h.phase, Status: status,
			Modified: h.modified, ReadOnly: h.owner != "" || h.usesController() && (h.routes.historyGap || !h.presentationWriterAvailable() || h.timelineMembers != nil && h.routes.writer == nil && sw == "unknown" || h.availability != "available"), Owner: h.owner, Error: h.failure,
		},
		Busy: s.Busy || h.pendingRun || routeBusy, Compacting: s.Compacting || h.routes.compact != nil,
		Model: view.ModelInfo(s.Model), Stats: view.Stats(s.Stats), Thinking: s.Thinking, Fast: h.fastEffective(),
		Steering: slices.Clone(s.Steering), FollowUp: slices.Clone(s.FollowUp),
		Working: view.Working(h.working.View()), MessageCount: s.MessageCount,
		Dialogs: slices.Clone(h.dialogs), Statuses: maps.Clone(h.statuses), Widgets: slices.Clone(h.widgets),
		Git:  h.git, // replaced on change, never mutated
		Plan: append([]view.PlanStep(nil), s.Plan...),
	}
	if h.segmented() {
		m.File = ""
	}
	for _, q := range h.routes.questions {
		m.Dialogs = append(m.Dialogs, q.view)
	}
	m.NativeDelete, m.DeleteAll = h.nativeDeleteHint(m.File)
	return m
}
func item(a session.Item) view.Item {
	v := view.Item{
		ID: a.ID, Role: a.Role, Text: a.Text, Thinking: a.Thinking,
		Source: a.Source, SegmentID: a.SegmentID, HistoryGap: a.HistoryGap,
		ToolID: a.ToolID, ToolName: a.ToolName, Arguments: a.Arguments, Details: a.Details,
		EstimatedTokens: a.EstimatedTokens, MessageIndex: a.MessageIndex,
		Running: a.Running, Error: a.Error, HasResult: a.HasResult,
	}
	if a.Compaction != nil {
		c := view.CompactionMetrics(*a.Compaction)
		v.Compaction = &c
	}
	for _, i := range a.Images {
		v.Images = append(v.Images, view.Image(i))
	}
	return v
}
func sameNonText(a, b view.Item) bool {
	return a.Source == b.Source && a.SegmentID == b.SegmentID && a.HistoryGap == b.HistoryGap && a.ID == b.ID && a.Role == b.Role && a.ToolID == b.ToolID && a.ToolName == b.ToolName &&
		a.MessageIndex == b.MessageIndex && a.EstimatedTokens == b.EstimatedTokens &&
		a.Running == b.Running && a.HasResult == b.HasResult && a.Error == b.Error &&
		bytes.Equal(a.Arguments, b.Arguments) && bytes.Equal(a.Details, b.Details) && slices.Equal(a.Images, b.Images) &&
		(a.Compaction == b.Compaction || a.Compaction != nil && b.Compaction != nil && *a.Compaction == *b.Compaction)
}
func (h *handle) publish() {
	busy := h.busy()
	wasBusy := h.routes.wasBusy
	h.routes.wasBusy = busy
	if wasBusy && !busy && !h.routes.paused && !h.routes.inFlight() && len(h.routes.queue) > 0 {
		if h.client != nil && h.routes.piSettlement == nil {
			h.routes.piSettlement = &piSettlement{client: h.client, queueOnly: true}
			h.checkPiSettlement()
		}
		if h.routes.writer != nil && h.routes.settle == nil {
			h.beginRouteSettlement(h.routes.writer, "", true, true, false)
		}
	}
	old := h.snapshot
	m := h.meta()
	p := proto.Patch{Session: h.id, Revision: old.Revision + 1}
	if !reflect.DeepEqual(old.Meta, m) {
		p.Meta = &m
	}
	// State.project installs a new slice; it never edits an earlier projection.
	// A metadata-only update can therefore reuse the existing wire transcript.
	next := old.Items
	n := len(h.state.Items)
	if len(h.projected) != n || (n != 0 && &h.projected[0] != &h.state.Items[0]) {
		h.projected = h.state.Items
		// Snapshots and patches are encoded before leaving this actor. Reuse
		// this backing array, comparing each old block before replacing it.
		if n > len(next) {
			next = slices.Grow(next, n-len(next))
		} else {
			clear(next[n:])
		}
		next = next[:n]
		for i, a := range h.state.Items {
			v := item(a)
			b := next[i]
			next[i] = v
			if p.Items != nil {
				continue
			}
			if i < len(old.Items) {
				if sameNonText(b, v) {
					if b.Text == v.Text && b.Thinking == v.Thinking {
						continue
					}
					if strings.HasPrefix(v.Text, b.Text) && strings.HasPrefix(v.Thinking, b.Thinking) {
						p.Deltas = append(p.Deltas, proto.ItemDelta{Index: i, ID: v.ID, Text: v.Text[len(b.Text):], Thinking: v.Thinking[len(b.Thinking):]})
						continue
					}
				}
			}
			p.Items = &proto.ItemsPatch{Start: i, Items: next[i:]}
		}
		if p.Items == nil && n < len(old.Items) {
			p.Items = &proto.ItemsPatch{Start: n, Items: []view.Item{}}
		}
	}
	if p.Items == nil && len(p.Deltas) == 0 && p.Meta == nil {
		return
	}
	h.advanceItemSizes(p, len(old.Items), next)
	h.snapshot = proto.Snapshot{Revision: p.Revision, Meta: m, Items: next}
	if old.Meta.SessionInfo != m.SessionInfo {
		h.s.update(h, m.SessionInfo)
	}
	h.emitPatch(p)
}
