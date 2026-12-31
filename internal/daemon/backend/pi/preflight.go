package pi

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// CheckNext runs before the dispatch permit; no setter has been attempted yet.
func (b *binding) CheckNext(ctx context.Context) error {
	if !b.d.cfg.FileAliases {
		return b.checkIdle(ctx)
	}
	_, err := b.nextState(ctx)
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
	serial, received   uint64
	busy, steerBlocked bool
	steering           []string // acknowledged operation IDs, never queue contents
	followUp           int      // follow-up count observed in queue_update, never contents
}

func (b *binding) activityStamp(ctx context.Context) (uint64, error) {
	return b.promptStamp(ctx, false)
}

func (b *binding) promptStamp(ctx context.Context, steer bool) (uint64, error) {
	s, err := b.readActivity(ctx, steer)
	return s.serial, err
}

func (b *binding) readActivity(ctx context.Context, steer bool) (readActivity, error) {
	// Responses bypass the event queue. The pump may already be offering
	// a sample computed before the last event preceding our RPC reply.
	through := b.c.EnqueuedEvents()
	for {
		select {
		case stamp := <-b.activity:
			if stamp.received < through {
				continue
			}
			// A native run vetoes idle reads, but not intentional steering.
			if !steer && stamp.busy || steer && stamp.steerBlocked {
				return readActivity{}, driver.ErrBusy
			}
			return stamp, nil
		case <-ctx.Done():
			return readActivity{}, ctx.Err()
		case <-b.done:
			return readActivity{}, driver.ErrClosed
		case <-b.joined:
			return readActivity{}, driver.ErrClosed
		}
	}
}

// Bracket the pre-send reads with the running pump, the sole consumer of
// Events. As at startup, the deadline bounds retries, not the first read.
func (b *binding) nextState(ctx context.Context) (runState, error) {
	return b.nextStateWith(ctx, func(ctx context.Context) (json.RawMessage, error) {
		return rpcEntries(ctx, b.c)
	})
}

func (b *binding) nextStateWith(ctx context.Context, readEntries func(context.Context) (json.RawMessage, error)) (runState, error) {
	deadline := time.Now().Add(2 * time.Second)
	metadataOnly := false
	for remaining := 3; ; remaining-- {
		before, err := b.activityStamp(ctx)
		if err != nil {
			return runState{}, err
		}
		var rawEntries json.RawMessage
		hasEntries := false
		if !metadataOnly {
			rawEntries, err = readEntries(ctx)
			switch {
			case errors.Is(err, rpc.ErrFrameTooLarge):
				rawEntries = nil
			case err != nil:
				return runState{}, err
			case len(rawEntries) == 0:
				return runState{}, errors.New("missing Pi get_entries data")
			default:
				hasEntries = true
			}
		}
		actual, err := b.runState(ctx)
		if err != nil {
			return runState{}, err
		}
		if hasEntries {
			expectID := b.guard.id
			if expectID == "" {
				expectID = actual.SessionID.value
			}
			if _, err := session.ExplicitLeaf(rawEntries, expectID); err != nil {
				return runState{}, err
			}
		}
		if err := actual.canDispatch(); err != nil {
			return runState{}, err
		}
		after, err := b.activityStamp(ctx)
		if err != nil {
			return runState{}, err
		}
		if before == after {
			return actual, ctx.Err()
		}
		if remaining == 1 || !time.Now().Before(deadline) {
			return runState{}, driver.ErrBusy
		}
		metadataOnly = !hasEntries
	}
}
