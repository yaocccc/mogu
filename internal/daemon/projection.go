package daemon

import (
	"bytes"
	"reflect"
	"slices"
	"strings"
	"unicode"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func (h *handle) sessionTitle() (string, bool) {
	if strings.TrimSpace(h.state.Name) != "" {
		return h.state.Name, false
	}
	stable := min(h.routes.stableN, len(h.state.Items))
	for i := range h.state.Items {
		it := &h.state.Items[i]
		if it.Role == "user" && strings.TrimSpace(it.Text) != "" {
			return defaultTitle(it.Text), i < stable
		}
	}
	return "New session", false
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
	routeBusy, compacting := h.routeDisplayBusy()
	status := proto.StatusIdle
	switch {
	case routeBusy:
		status = proto.StatusWorking
	case h.phase == proto.PhaseFailed:
		status = proto.StatusError
	}
	sw, intents := h.routePresentation()
	title, hasStableUser := h.sessionTitle()
	m := proto.SessionMeta{SwitchState: sw, Intents: intents,
		PendingOperations: h.routes.pending, QueuedPreviews: h.routes.queue.previews(), QueuePaused: h.routes.paused,
		SessionInfo: proto.SessionInfo{ActiveRoute: h.routes.active, ActiveThinking: h.routes.activeThinking, BindingEpoch: h.routes.epoch,
			Session: h.id, NativeID: s.ID, File: h.file, Cwd: s.Cwd, ProjectCwd: h.projectCWD,
			Hidden: h.hidden, LogicalID: h.logicalID, ParentLogicalID: h.parentID, Source: h.source, Availability: h.availability,
			Name: s.Name, Title: title, Phase: h.phase, Status: status,
			Modified: h.modified, ReadOnly: !h.presentationWriterAvailable() || !h.ownerAvailable(), Error: h.failure,
		},
		Busy: routeBusy, Compacting: compacting,
		Model: s.Model, Stats: s.Stats, Thinking: s.Thinking,
		Working: h.working.View(), MessageCount: s.MessageCount,
		Git: h.git, // replaced on change, never mutated
	}
	h.interaction.project(&m)
	h.routes.live.project(&m)
	if f := h.routes.live.frame; f != nil && f.Title != "" && strings.TrimSpace(s.Name) == "" && !hasStableUser {
		m.Title = defaultTitle(f.Title)
	}
	if w := m.Working; w.Active && !w.Started.IsZero() {
		m.WorkingStartedAt = w.Started.UnixMilli()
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
		reflect.DeepEqual(a.Display, b.Display) &&
		a.Source == b.Source && a.ID == b.ID && a.Role == b.Role && a.ToolID == b.ToolID && a.ToolName == b.ToolName &&
		a.MessageIndex == b.MessageIndex && a.EstimatedTokens == b.EstimatedTokens &&
		a.Running == b.Running && a.HasResult == b.HasResult && a.Error == b.Error &&
		bytes.Equal(a.Arguments, b.Arguments) && bytes.Equal(a.Details, b.Details) && slices.Equal(a.Images, b.Images) &&
		samePtr(a.Compaction, b.Compaction)
}

func samePtr[T comparable](a, b *T) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// sessionProjection is owned by the session actor.
type sessionProjection struct {
	snapshot proto.Snapshot
}

func (s *sessionProjection) captureSnapshot() proto.Snapshot {
	return s.snapshot
}

func (s *sessionProjection) advance(m *proto.SessionMeta, items []view.Item, refresh bool) (proto.Patch, bool) {
	old := &s.snapshot
	p := proto.Patch{Session: m.Session, Revision: old.Revision + 1}
	if !reflect.DeepEqual(&old.Meta, m) {
		meta := *m
		p.Meta = &meta
	}
	next := nonNilJSONSlice(items)
	diffItems(&p, old.Items, next)
	if p.Items == nil && len(p.Deltas) == 0 && p.Meta == nil && !refresh {
		s.snapshot.Items = next
		return proto.Patch{}, false
	}
	s.snapshot = proto.Snapshot{Revision: p.Revision, Meta: *m, Items: next}
	return p, true
}

// Both projections are immutable. Emit append-only deltas up to the
// first replacement, then share the remaining suffix with the snapshot.
func diffItems(p *proto.Patch, old, next []view.Item) {
	common := min(len(old), len(next))
	start := 0
	if common > 0 && &old[0] == &next[0] {
		start = common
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
