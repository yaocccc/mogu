package pi

import (
	"context"
	"encoding/json"
	"reflect"
	"time"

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
// title and compaction metadata remain intact.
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
		SessionName string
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
	_ = json.Unmarshal(raw, &extra)
	if update.Model == nil && update.Compacting == nil {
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

// New runs and compaction edges invalidate the request pointer, but
// compaction preserves a pending settlement's full stats read.
type stateRead struct {
	window           int
	full             bool
	orphanCompaction bool
	idleOnly         bool
}

type stateResult struct {
	update driver.StateUpdate
	idle   idleObservation
}

func (b *binding) refreshState(ctx context.Context, req *stateRead, previous view.Stats) stateResult {
	var result stateResult
	if b.refreshStats && !req.idleOnly {
		result.update = b.readStats(ctx, req, previous)
	}
	// Share the serialized reader, not the stats result or its deadline.
	if req.orphanCompaction {
		q, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		result.idle, _ = b.observeIdle(q)
	}
	return result
}

func (b *binding) readStats(ctx context.Context, req *stateRead, previous view.Stats) driver.StateUpdate {
	ctx, cancel := context.WithTimeout(ctx, statsTimeout)
	defer cancel()
	var update driver.StateUpdate
	raw, err := rpcStats(ctx, b.c)
	if err != nil {
		return update
	}
	if req.full {
		update.Stats = fullStats(raw, req.window)
	} else if stats := previous; rpcApplyContextStats(&stats, raw) {
		// A model turn or compaction updates context only. Session totals
		// remain those of the last full snapshot until the run settles.
		update.Stats = &stats
	}
	if update.Stats != nil && reflect.DeepEqual(*update.Stats, previous) {
		update.Stats = nil
	}
	return update
}
