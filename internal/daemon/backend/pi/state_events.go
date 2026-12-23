package pi

import (
	"context"
	"encoding/json"
	"reflect"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/view"
)

const statsTimeout = time.Second

func (b *binding) InitialState() *driver.StateUpdate { return b.initial }

func settingsDisplay(model view.ModelInfo, level *string) *driver.StateUpdate {
	return &driver.StateUpdate{Model: &model, Thinking: level}
}

// Only the startup snapshot seeds native display state, and resumed writers
// also rely on Model and Thinking to attest applied selection. Duplicate or
// case-aliased setting fields must not attest settings, while independent
// title, queue and compaction metadata remain intact.
func initialDisplay(raw json.RawMessage) (*driver.StateUpdate, string) {
	var model struct {
		Model draftField[stateModel]
	}
	var thinking struct {
		ThinkingLevel draftField[*string]
	}
	var compact struct {
		IsCompacting *bool
	}
	var extra struct {
		SessionName        string
		Steering, FollowUp []string
	}
	var update driver.StateUpdate
	if json.Unmarshal(raw, &model) == nil {
		m := model.Model.value.info()
		if m.ID != "" && m.Provider != "" {
			// A missing, malformed or conflicting level cannot attest settings,
			// but does not erase independently reported startup metadata.
			var level *string
			if json.Unmarshal(raw, &thinking) == nil {
				level = thinking.ThinkingLevel.value
			}
			update = *settingsDisplay(m, level)
		}
	}
	if json.Unmarshal(raw, &compact) == nil {
		update.Compacting = compact.IsCompacting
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

func (b *binding) refreshState(ctx context.Context, req *stateRead, previous view.Stats) driver.StateUpdate {
	ctx, cancel := context.WithTimeout(ctx, statsTimeout)
	defer cancel()
	var update driver.StateUpdate
	if q := req.queue; req.full && q != nil && len(q.Steering)+len(q.FollowUp) > 0 {
		// Settlement alone does not imply that follow-ups were consumed.
		st, err := b.runState(ctx)
		if err != nil {
			return update
		}
		if st.PendingMessageCount.value != nil && *st.PendingMessageCount.value == 0 {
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
