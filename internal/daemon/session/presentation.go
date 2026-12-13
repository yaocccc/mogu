package session

import (
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/extensionapi"
)

// Optional projection state contains only neutral display data and an
// instance-owned capability. A zero State has no optional projections.
type extensionState struct {
	Plan         []PlanStep
	PlanRevision uint64
	projection   extensionapi.SessionProjection
}
type PlanStep = extensionapi.PlanStep

// CompactionMetrics describe the same committed history before and after a cut.
type CompactionMetrics = extensionapi.CompactionMetrics

// SetExtensionProjection binds an optional projector before history is loaded.
// A projector must not be shared between states. Replacing a projector requires
// reloading history to populate its derived state; nil disables projection.
func (s *State) SetExtensionProjection(p extensionapi.SessionProjection) {
	s.projection = p
	s.syncExtensionView()
	s.project()
}
func (s *extensionState) syncExtensionView() {
	if s.projection == nil {
		s.Plan = nil
		s.PlanRevision = 0
		return
	}
	v := s.projection.View()
	if v.PlanRevision == s.PlanRevision && slices.Equal(v.Plan, s.Plan) {
		return
	}
	s.Plan = append([]PlanStep(nil), v.Plan...)
	s.PlanRevision = v.PlanRevision
}
func (s *extensionState) Reset() {
	if s.projection != nil {
		s.projection.Reset()
	}
	s.syncExtensionView()
}

func (s *State) observeExtensionEvent(event extensionapi.SessionEvent) {
	if s.projection != nil {
		s.projection.ObserveEvent(event)
		s.syncExtensionView()
	}
}
func projectionEntry(e entry) extensionapi.SessionEntry {
	return extensionapi.SessionEntry{Type: e.Type, ID: e.ID, CustomType: e.CustomType, Data: e.Data}
}
func projectionMessage(m message) extensionapi.SessionMessage {
	return extensionapi.SessionMessage{Role: m.Role, ToolName: m.ToolName, ToolCallID: m.ToolCallID, Details: m.Details, IsError: m.IsError}
}

// Replay the reconciled history on the owner only. The raw snapshot may
// omit details supplied by live events, including final tool results.
func (s *State) replayExtensions(path []entry, branched bool) {
	if s.projection == nil {
		return
	}
	entries := make([]extensionapi.SessionEntry, len(path))
	for i, e := range path {
		entries[i] = projectionEntry(e)
	}
	snapshot := s.projection.NewSnapshot(entries)
	if snapshot == nil {
		return
	}
	recordIndex := 0
	for _, e := range slices.Backward(path) {
		snapshot.ObserveEntry(projectionEntry(e))
		switch e.Type {
		case "message":
			snapshot.ObserveMessage(projectionMessage(s.records[recordIndex].msg))
		case "compaction":
			r := &s.records[recordIndex]
			r.projection = nil // Only the small summary needs refreshing.
			if m := snapshot.Compaction(e.ID); m != nil {
				r.compaction = new(*m)
			}
		case "branch_summary":
		default:
			continue
		}
		recordIndex++
	}
	s.projection.Commit(snapshot, branched)
	s.syncExtensionView()
}

func (s *State) observeExtensionMessage(m message, finished bool) {
	if s.projection != nil {
		s.projection.ObserveMessage(projectionMessage(m), finished)
		s.syncExtensionView()
	}
}
func (s *State) observeExtensionFallback(messages []message) {
	if s.projection == nil {
		return
	}
	values := make([]extensionapi.SessionMessage, len(messages))
	for i, m := range messages {
		values[i] = projectionMessage(m)
	}
	s.projection.ObserveFallback(values, len(s.records) != 0)
	s.syncExtensionView()
}
func (s *State) hideExtensionMessage(m message) bool {
	return s.projection != nil && s.projection.HideMessage(m.Role, m.CustomType)
}
