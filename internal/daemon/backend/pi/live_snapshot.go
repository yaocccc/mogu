package pi

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/maputil"
)

// Binding-local, not history-derived. Keep the ordering fence past settlement
// but never carry an old observer into the next run.
type backgroundCall struct {
	name, batch string
	revision    uint64
	finished    bool
	started     time.Time
}

func decodeToolSnapshot(id, name string, details json.RawMessage) *driver.ToolSnapshot {
	if len(details) > pirpc.MaxToolDetails || !bytes.Contains(details, []byte(`"background"`)) {
		return nil
	}
	var v struct {
		Background                bool
		OriginToolCallID, BatchID string
		Revision, FinishedAt      uint64
	}
	if json.Unmarshal(details, &v) != nil || !v.Background || v.OriginToolCallID != id || v.BatchID == "" {
		return nil
	}
	return &driver.ToolSnapshot{ToolID: id, ToolName: name, BatchID: v.BatchID, Revision: v.Revision, FinishedAt: v.FinishedAt, Details: details}
}

func (r *runEvents) registerBackground(e *driver.Event) {
	s := decodeToolSnapshot(e.ItemID, e.Display.ToolName, e.Display.Details)
	if s == nil || !s.MatchesReceipt(e.Live) {
		return
	}
	if len(r.background) >= maxLiveRows {
		// Keep even finished calls fenced while a replayed receipt could
		// overwrite this run's usage. Never evict a pending subscription.
		for id, c := range r.background {
			if c.finished && c.started != r.live.working.Started {
				delete(r.background, id)
				break
			}
		}
		if len(r.background) >= maxLiveRows {
			return
		}
	}
	maputil.Put(&r.background, s.ToolID, backgroundCall{
		name: s.ToolName, batch: s.BatchID, revision: s.Revision, started: r.live.working.Started,
	})
	e.State.Snapshot = s
}

func (r *runEvents) toolSnapshot(n *pirpc.ToolSnapshot) (driver.Event, bool) {
	c, ok := r.background[n.ToolCallID]
	if !ok || c.finished || c.name != n.ToolName {
		return driver.Event{}, false
	}
	s := decodeToolSnapshot(n.ToolCallID, n.ToolName, n.Details)
	if s == nil || s.BatchID != c.batch || s.Revision <= c.revision {
		return driver.Event{}, false
	}
	c.revision, c.finished = s.Revision, s.FinishedAt != 0
	r.background[s.ToolID] = c
	state := &driver.StateUpdate{Snapshot: s}
	w := &r.live.working
	if u, ok := w.Extensions.(namedToolUsage); ok && c.started == w.Started {
		u.ApplyToolDetails(s.ToolName, s.ToolID, s.Details)
		state.Working = new(w.View())
	}
	return driver.Event{Kind: driver.StateUpdated, State: state}, true
}
