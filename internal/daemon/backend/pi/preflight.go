package pi

import (
	"context"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// CheckNext runs before the dispatch permit. Only a known busy writer or
// overtaken read may return to the queue; no setter has been attempted yet.
func (b *binding) CheckNext(ctx context.Context) error {
	if !b.d.cfg.FileAliases {
		return b.checkIdle(ctx)
	}
	_, err := b.nextSnapshot(ctx)
	return safeBindingError(err)
}

func (b *binding) checkIdle(ctx context.Context) error {
	idle, err := b.ConfirmIdle(ctx)
	if err != nil {
		return safeBindingError(err)
	}
	if !idle {
		return driver.ErrBusy
	}
	return nil
}

type readActivity struct {
	serial, received uint64
	busy             bool
}

func (b *binding) activityStamp(ctx context.Context) (uint64, error) {
	// Responses bypass the event queue. The pump may already be offering
	// a sample computed before the last event preceding our RPC reply.
	through := b.c.EnqueuedEvents()
	for {
		select {
		case stamp := <-b.activity:
			if stamp.received < through {
				continue
			}
			// A native start without its matching end vetoes a stale idle read.
			if stamp.busy {
				return 0, driver.ErrBusy
			}
			return stamp.serial, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-b.done:
			return 0, driver.ErrClosed
		case <-b.joined:
			return 0, driver.ErrClosed
		}
	}
}

func (b *binding) decodeVerifiedSnapshot(snapshot *session.PreparedSnapshot, err error, markDrift bool) (session.State, error) {
	var identity *pirpc.IdentityError
	if errors.As(err, &identity) {
		if markDrift {
			b.guard.drift.Store(true)
		}
		return session.State{}, driver.ErrHistory
	}
	if err != nil {
		return session.State{}, err
	}
	var state session.State
	state.ApplySnapshot(snapshot)
	if !validOptionalCWD(state.Cwd, b.cwd) {
		if markDrift {
			b.guard.drift.Store(true)
		}
		return session.State{}, driver.ErrHistory
	}
	return state, nil
}

// Bracket the reads with the running pump, the sole consumer of Events.
// As at startup, the deadline bounds retries, not the first read.
func (b *binding) nextSnapshot(ctx context.Context) (runState, error) {
	deadline := time.Now().Add(2 * time.Second)
	metadataOnly := false
	for remaining := 3; ; remaining-- {
		before, err := b.activityStamp(ctx)
		if err != nil {
			return runState{}, err
		}
		snapshot, err := pirpc.QuerySnapshot(ctx, b.c, b.guard.path, b.guard.id, session.SnapshotPreparation{}, metadataOnly)
		_, err = b.decodeVerifiedSnapshot(snapshot, err, true)
		if err != nil {
			return runState{}, err
		}
		// Recheck disk identity and require explicit activity fields, including
		// the pending count that the display snapshot does not preserve.
		actual, err := b.runState(ctx)
		if err != nil {
			return runState{}, err
		}
		if !snapshot.Activity().Valid() {
			return runState{}, driver.ErrUnavailable
		}
		if !snapshot.Activity().Idle() {
			return runState{}, driver.ErrBusy
		}
		if err := actual.canDispatch(); err != nil {
			return runState{}, err
		}
		after, err := b.activityStamp(ctx)
		if err != nil {
			return runState{}, err
		}
		provider, id, level, complete := snapshot.LiveSettings()
		if !complete || provider == "" {
			return runState{}, driver.ErrUnavailable
		}
		if before == after {
			if provider != actual.Model.value.Provider.value || id != actual.Model.value.ID.value || level != *actual.ThinkingLevel.value {
				return runState{}, driver.ErrUnavailable
			}
			return actual, ctx.Err()
		}
		if remaining == 1 || !time.Now().Before(deadline) {
			return runState{}, driver.ErrBusy
		}
		metadataOnly = !snapshot.HasEntries()
	}
}
