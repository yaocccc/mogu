package sessionview

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestSnapshotMetricsPreferNewestActiveAncestor(t *testing.T) {
	metric := func(id string, before int) Entry {
		raw, err := json.Marshal(map[string]any{"version": 1, "compactionId": "c", "estimated": true, "beforeTokens": before, "afterTokens": 2})
		require.NoError(t, err)
		return Entry{ID: id, Type: "custom", CustomType: "sol-pi-online-context-metrics-v1", Data: raw}
	}
	var s State
	p := s.NewSnapshot([]Entry{metric("new", 40), metric("old", 20)})
	got := p.Compaction("c")
	require.Thatf(t, got != nil && got.BeforeTokens == 40, "newest metric lost: %#v", got)
	require.That(t, p.Compaction("unrelated") == nil && s.NewSnapshot(nil).Compaction("c") == nil, "metrics escaped their active branch")
	require.That(t, HideMessage("custom", "web-search-content-ready") && !HideMessage("custom", "other"), "Web composition is missing or too broad")
}

func TestSnapshotsDoNotShareAnnotations(t *testing.T) {
	var first State
	entries := []Entry{{Type: "custom", CustomType: "sol-pi-online-context-metrics-v1", Data: json.RawMessage(`{"version":1,"compactionId":"c","estimated":true,"beforeTokens":40,"afterTokens":2}`)}}
	a := first.NewSnapshot(entries)
	b := first.Clone().NewSnapshot(entries)
	a.Compaction("c").BeforeTokens = 1
	require.That(t, b.Compaction("c").BeforeTokens == 40 && first.NewSnapshot(nil).Compaction("c") == nil, "a snapshot retained another owner's annotations")
}
