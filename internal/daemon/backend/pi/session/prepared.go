package session

import (
	"encoding/json"
	"errors"

	shared "github.com/yaocccc/mogu/internal/daemon/session"
)

// SnapshotPreparation carries route-level options for off-loop history reads.
type SnapshotPreparation struct {
	Request shared.SnapshotPreparation
}

type uniqueField[T any] struct {
	value T
	set   bool
}

func (v *uniqueField[T]) UnmarshalJSON(raw []byte) error {
	if v.set {
		return errors.New("duplicate JSON field")
	}
	v.set = true
	return json.Unmarshal(raw, &v.value)
}

// NativeActivity requires explicit get_state evidence for every dispatch.
// Optional native input lists can veto idle, but their contents are never kept.
type NativeActivity struct {
	IsStreaming, IsCompacting uniqueField[*bool]
	PendingMessageCount       uniqueField[*int]
	Steering, FollowUp        uniqueField[pendingInput]
}

type pendingItem struct{}

func (*pendingItem) UnmarshalJSON([]byte) error { return nil }

type pendingInput int

func (p *pendingInput) UnmarshalJSON(raw []byte) error {
	var items []pendingItem
	if len(raw) < 2 || raw[0] != '[' || json.Unmarshal(raw, &items) != nil {
		return errors.New("invalid Pi pending input")
	}
	*p = pendingInput(len(items))
	return nil
}

func (a NativeActivity) Valid() bool {
	return a.IsStreaming.value != nil && a.IsCompacting.value != nil &&
		a.PendingMessageCount.value != nil && *a.PendingMessageCount.value >= 0
}

// CanSteer permits more native input during a stream, never during compaction.
func (a NativeActivity) CanSteer() bool {
	return a.Valid() && *a.IsStreaming.value && !*a.IsCompacting.value
}

func (a NativeActivity) HasPending() bool {
	return a.Valid() && (*a.PendingMessageCount.value > 0 || a.Steering.value > 0 || a.FollowUp.value > 0)
}

// MatchesSteeringOnly reports whether get_state is consistent with exactly n
// pending steering items and no follow-up items.
func (a NativeActivity) MatchesSteeringOnly(n int) bool {
	return a.Valid() && n > 0 && *a.PendingMessageCount.value == n &&
		a.FollowUp.value == 0 && (!a.Steering.set || int(a.Steering.value) == n)
}

// Stopped excludes both streaming and compaction, but not retained input.
func (a NativeActivity) Stopped() bool {
	return a.Valid() && !*a.IsStreaming.value && !*a.IsCompacting.value
}

func (a NativeActivity) Idle() bool {
	return a.Stopped() && !a.HasPending()
}

// PreviewInfo is read-only metadata extracted from a Pi JSONL session file
// without building display items.
type PreviewInfo struct {
	Model    ModelInfo
	Thinking string
	Stats    Stats
	Gap      bool
}

// PreviewFileMetadata validates a Pi session file's active branch and extracts
// recorded model, thinking level and usage stats without projecting items.
func PreviewFileMetadata(path string) (Header, PreviewInfo, error) {
	header, history, err := readPreviewHistory(path)
	if err != nil {
		return header, PreviewInfo{}, err
	}
	entries := history.entries
	parsed, err := snapshotFromEntries(entries, history.leaf, false, true)
	if err != nil {
		return header, PreviewInfo{}, err
	}
	meta := preparePreviewMetadata(entries, parsed)
	return header, PreviewInfo{
		Model:    meta.model,
		Thinking: meta.thinking,
		Stats:    meta.stats,
		Gap:      history.incomplete,
	}, nil
}
