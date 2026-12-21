package daemon

import (
	"bytes"
	"maps"
	"reflect"
	"slices"
	"strings"
	"unicode"

	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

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
	turnCompact := h.routes.control.phase == controlCompact && !h.routes.control.compact.inPlace
	routeBusy := h.routes.stopping || h.routes.sending != nil || len(h.routes.turns) != 0 || turnCompact
	p := h.routes.settle
	stopped := p != nil && p.retained && !h.routes.unkeyedStarted && p.next == nil
	if stopped {
		// Only the terminated run is idle. Its receipts still fence admission.
		routeBusy = h.routes.stopping || h.routes.sending != nil || turnCompact
	}
	routeBusy = routeBusy || h.observingRun()
	status := proto.StatusIdle
	switch {
	case len(h.dialogs) > 0:
		status = proto.StatusWaiting
	case routeBusy:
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
			Modified: h.modified, ReadOnly: !h.presentationWriterAvailable() || !h.ownerAvailable(), Error: h.failure,
		},
		Busy: routeBusy, Compacting: turnCompact,
		Model: s.Model, Stats: s.Stats, Thinking: s.Thinking,
		Working: h.working.View(), MessageCount: s.MessageCount,
		Dialogs: slices.Clone(h.dialogs), Statuses: maps.Clone(h.statuses), Widgets: slices.Clone(h.widgets),
		Git: h.git, // replaced on change, never mutated
	}
	h.routes.live.project(&m)
	if stopped && p.stopQueue != nil {
		// A post-settlement stats refresh may omit retained steering.
		m.Steering, m.FollowUp = slices.Clone(p.stopQueue.Steering), slices.Clone(p.stopQueue.FollowUp)
	}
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
	busy := h.busy()
	wasBusy := h.routes.wasBusy
	h.routes.wasBusy = busy
	if wasBusy && !busy && !h.routes.paused && !h.routes.inFlight() && len(h.routes.queue) > 0 {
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
