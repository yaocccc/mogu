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

func fullStats(raw json.RawMessage) *view.Stats {
	var s session.State
	if len(raw) == 0 || raw[0] != '{' || s.LoadStats(raw) != nil {
		return nil
	}
	return new(s.Stats)
}

// The pump keeps at most one read in flight and one latest request. Replacing
// the request also invalidates a late reply, including across adjacent runs.
type stateRead struct {
	full  bool
	queue *driver.QueueSnapshot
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
		update.Stats = fullStats(raw)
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
