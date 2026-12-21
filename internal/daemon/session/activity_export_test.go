package session

import (
	"context"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

// White-box probes for the source integration tests, which import adapters
// that themselves implement the session contract.
func (c ActivityCache) ScannedFiles() map[string]ActivityFile { return c.files }
func (c ActivityCache) StartDay() int                         { return c.start }

var LoadActivityShard = loadShard
var SaveActivityLedger = saveLedgerJSON
var ActivityLock = activityLock

func CountActivity(ctx context.Context, files map[string]ActivityFile, now time.Time) (*DashboardStats, error) {
	w := NewActivityWindow(now)
	c := ActivityCache{files: files, start: ActivityDay(w.Start)}
	err := c.countActivity(ctx, &w, now)
	return w.Stats, err
}

func ObservedEvents(ctx context.Context, path string, f ActivityFile) ([]observedEvent, error) {
	obs, err := (ActivityCache{files: map[string]ActivityFile{path: f}}).observations(ctx)
	var events []observedEvent
	for _, day := range obs {
		for _, o := range day {
			events = append(events, o.e)
		}
	}
	return events, err
}

// A shard written before copies were tracked keeps the extra copy's event. It
// is folded into the parent's event the next time that copy is replayed.
func TestActivityLedgerFoldsStoredCopyOnReplay(t *testing.T) {
	stamp := time.Date(2026, 4, 18, 12, 0, 0, 0, time.UTC)
	usage := func(input int64, known TokenFields) *ActivityUsage {
		return &ActivityUsage{Values: [4]int64{input}, Known: known}
	}
	kept := observedEvent{Stamp: stamp, Session: "first", Assistant: true}
	shard := activityShard{
		Events:  map[string]observedEvent{"first": kept, "copy": {Stamp: stamp, Session: "second", Assistant: true, Calls: 2, Usage: usage(5, TokenInput)}},
		Aliases: map[string]string{"parent": "first"},
	}
	replay := observation{key: "copy", parentAlias: "parent", e: shard.Events["copy"]}
	require.That(t, shard.merge(replay), "fold did not mark the shard dirty")
	got, exists := shard.Events["first"]
	_, orphan := shard.Events["copy"]
	require.Thatf(t, !(orphan) && exists && len(shard.Events) == 1, "copy still stored separately: %+v", shard.Events)
	require.Thatf(t, got.Session == "first" && got.Calls == 2 && got.Usage != nil && got.Usage.Values[0] == 5 && shard.Aliases["copy"] == "first", "folded event: %+v aliases=%v", got, shard.Aliases)
	require.That(t, !shard.merge(replay) && len(shard.Events) == 1 && shard.Events["first"].Calls == 2, "second replay changed the merged event")
}
