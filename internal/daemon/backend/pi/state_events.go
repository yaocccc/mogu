package pi

import (
	"context"
	"encoding/json"
	"reflect"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/view"
)

const statsTimeout = time.Second

func (b *binding) InitialState() *driver.StateUpdate { return b.initial }

func (st runState) display() *driver.StateUpdate {
	st.Model.BaseURL = "" // May contain credentials.
	return &driver.StateUpdate{Model: &st.Model, Thinking: &st.ThinkingLevel}
}

// Only the startup snapshot seeds native display state. A later settings
// readback must not replace a queue or compaction event already in the pump.
func initialDisplay(raw json.RawMessage) (*driver.StateUpdate, string) {
	var st runState
	var extra struct {
		SessionName        string
		Steering, FollowUp []string
	}
	var update driver.StateUpdate
	if json.Unmarshal(raw, &st) == nil {
		if st.Model.ID != "" && st.Model.Provider != "" {
			update = *st.display()
		}
		update.Compacting = st.IsCompacting
	}
	if json.Unmarshal(raw, &extra) == nil && (extra.Steering != nil || extra.FollowUp != nil) {
		update.Queue = &driver.QueueSnapshot{Steering: extra.Steering, FollowUp: extra.FollowUp}
	}
	if update.Model == nil && update.Queue == nil && update.Compacting == nil {
		return nil, extra.SessionName
	}
	return &update, extra.SessionName
}

func fullStats(raw json.RawMessage, window int) *view.Stats {
	var s session.State
	s.Model.ContextWindow = window
	if len(raw) == 0 || raw[0] != '{' || s.LoadStats(raw) != nil {
		return nil
	}
	return new(s.Stats)
}

// The request pointer identifies the stats generation. Compaction invalidates
// it, but not a pending settlement's full read or its queue check.
type stateRead struct {
	run    uint64
	window int
	full   bool
	queue  *driver.QueueSnapshot
}

func (r *runEvents) startRead() *stateRead {
	req := r.request
	req.run, req.window, req.full = r.run, r.window, r.needFull
	// Check only the queue observed at settlement, and only once.
	if r.checkQueue == r.queue {
		req.queue = r.checkQueue
	}
	r.checkQueue = nil
	return req
}

func (r *runEvents) finishRead(req *stateRead, update *driver.StateUpdate) {
	if req == r.request {
		r.request, r.needFull = nil, false
	} else {
		update.Stats = nil
	}
	// A stale stats reply can still carry valid evidence for this queue.
	if req.run != r.run || req.queue != r.queue {
		update.Queue = nil
	} else if update.Queue != nil {
		r.queue = update.Queue
	}
}

func (b *liveBinding) refreshState(ctx context.Context, req *stateRead, previous view.Stats) driver.StateUpdate {
	ctx, cancel := context.WithTimeout(ctx, statsTimeout)
	defer cancel()
	var update driver.StateUpdate
	if q := req.queue; req.full && q != nil && len(q.Steering)+len(q.FollowUp) > 0 {
		// Settlement alone does not imply that follow-ups were consumed.
		st, err := b.runState(ctx)
		if err != nil {
			return update
		}
		if st.PendingMessageCount != nil && *st.PendingMessageCount == 0 {
			update.Queue = &driver.QueueSnapshot{}
		}
	}
	raw, err := pirpc.Stats(ctx, b.c)
	if err != nil {
		return update
	}
	if req.full {
		update.Stats = fullStats(raw, req.window)
	} else if stats := previous; pirpc.ApplyContextStats(&stats, raw) {
		// A model turn or compaction updates context only. Session totals
		// remain those of the last full snapshot until the run settles.
		update.Stats = &stats
	}
	if update.Stats != nil && reflect.DeepEqual(*update.Stats, previous) {
		update.Stats = nil
	}
	return update
}
