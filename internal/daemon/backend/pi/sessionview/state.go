// Package sessionview composes optional, read-only extension projections.
// It accepts native protocol data, never imports the host session package and
// never reads extension files or changes the backend's state.
package sessionview

import "github.com/yaocccc/mogu/internal/daemon/extensionapi"

type Entry = extensionapi.SessionEntry

// State keeps all branch-specific data in independent snapshots.
type State struct{}

var _ extensionapi.SessionProjection = (*State)(nil)

func (s *State) Clone() *State { return &State{} }

func (s *State) HideMessage(role, customType string) bool { return HideMessage(role, customType) }

// HideMessage suppresses agent-only background notifications (optional Web
// extension policy), not their native records or message ordinals. Hidden
// messages still participate in native record counting and history. Unknown
// custom message types remain visible.
func HideMessage(role, customType string) bool {
	return role == "custom" && customType == "web-search-content-ready"
}

type snapshot map[string]*extensionapi.CompactionMetrics

// NewSnapshot receives active ancestry newest first, so the first matching
// annotation for each compaction wins.
func (s *State) NewSnapshot(ancestry []Entry) extensionapi.SessionSnapshot {
	metrics := snapshot{}
	for _, e := range ancestry {
		if id, value := MetricsFromEntry(e.Type, e.CustomType, e.Data); value != nil && metrics[id] == nil {
			metrics[id] = value
		}
	}
	return metrics
}

func (p snapshot) Compaction(id string) *extensionapi.CompactionMetrics { return p[id] }
