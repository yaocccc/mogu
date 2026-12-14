package session

import (
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/extensionapi"
)

// CompactionMetrics describe the same committed history before and after a cut.
type CompactionMetrics = extensionapi.CompactionMetrics

// SetExtensionProjection binds an optional projector before history is loaded.
// Replacing a projector requires reloading history for checkpoint annotations.
func (s *State) SetExtensionProjection(p extensionapi.SessionProjection) {
	s.projection = p
	s.project()
}

// Replay checkpoint annotations only after the entire branch has been
// validated and adopted by the owner.
func (s *State) replayExtensions(path []entry) {
	if s.projection == nil {
		return
	}
	entries := make([]extensionapi.SessionEntry, len(path))
	for i, e := range path {
		entries[i] = extensionapi.SessionEntry{Type: e.Type, ID: e.ID, CustomType: e.CustomType, Data: e.Data}
	}
	snapshot := s.projection.NewSnapshot(entries)
	if snapshot == nil {
		return
	}
	recordIndex := 0
	for _, e := range slices.Backward(path) {
		switch e.Type {
		case "compaction":
			if m := snapshot.Compaction(e.ID); m != nil {
				r := &s.records[recordIndex]
				r.projection = nil // Only the small summary needs refreshing.
				r.compaction = new(*m)
			}
		case "message", "branch_summary":
		default:
			continue
		}
		recordIndex++
	}
}

func (s *State) hideExtensionMessage(m message) bool {
	return s.projection != nil && s.projection.HideMessage(m.Role, m.CustomType)
}
