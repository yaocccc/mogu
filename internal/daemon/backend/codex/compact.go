package codex

import (
	"context"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/maputil"
)

// thread/compact/start returns {}, not a turn ID. Reserve the next turn on
// the owned, drained idle thread before writing. Its events can precede the ACK.
type compactTurn struct {
	itemDone bool // event pump only
	result   chan error

	// When the binding guard is full, keep only enough negative evidence
	// to reject a replayed start during this already admitted control.
	excluded      map[string]bool
	excludedBytes int
}

// A compact has no keyed ACK that could claim an early completion. Bound
// these temporary IDs by bytes instead of spending the keyed outcome slots.
func (c *compactTurn) exclude(turn string) bool {
	if c.excluded[turn] {
		return true
	}
	// Match the keyed buffer's allowance for maximum-length native IDs.
	const overhead = 32
	const budget = maxEarlyTerminals * (1024 + overhead)
	cost := len(turn) + overhead
	if cost > budget-c.excludedBytes {
		return false // cannot safely distinguish a replay from the real start
	}
	c.excludedBytes += cost
	maputil.Put(&c.excluded, turn, true)
	return true
}

func (b *binding) CompactWritten(ctx context.Context, instructions string, written chan<- struct{}) (err error) {
	if instructions != "" {
		if written != nil {
			close(written)
		}
		return driver.ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	idle, err := b.ConfirmIdle(ctx)
	b.mu.Lock()
	if err != nil || !idle || !b.canStartTurn() {
		b.mu.Unlock()
		if written != nil {
			close(written)
		}
		if err != nil {
			return err
		}
		return driver.ErrBusy
	}
	c := &compactTurn{result: make(chan error, 1)}
	b.sending, b.compact, b.operation, b.candidate = true, c, "", ""
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		if b.candidate != "" && errors.Is(err, driver.ErrUnavailable) {
			// A rejection contradicting observed execution is not safe to retry.
			err = driver.ErrDeliveryUnknown
		}
		if errors.Is(err, driver.ErrDeliveryUnknown) {
			b.unknown = true
		}
		b.sending, b.compact = false, nil
		b.signal()
		b.mu.Unlock()
	}()

	var ack *struct{}
	ackCtx, stopAck := context.WithTimeout(ctx, 30*time.Second)
	w, before, err := b.c.CallTurnWritten(ackCtx, "thread/compact/start", map[string]string{"threadId": b.src.Key.ID}, &ack, written)
	stopAck()
	if err != nil {
		var remote *rpc.RemoteError
		if errors.As(err, &remote) && (remote.Code == -32601 || remote.Code == -32602) {
			if e := b.drainThrough(ctx, before); e != nil {
				return errors.Join(driver.ErrDeliveryUnknown, e)
			}
			return driver.ErrUnavailable
		}
		if !w && !errors.Is(err, rpc.ErrUnknown) {
			return err
		}
		return errors.Join(driver.ErrDeliveryUnknown, err)
	}
	if ack == nil {
		return driver.ErrDeliveryUnknown
	}
	select {
	case err, ok := <-c.result:
		if !ok {
			return errors.Join(driver.ErrDeliveryUnknown, driver.ErrClosed)
		}
		return err
	case <-ctx.Done():
		return errors.Join(driver.ErrDeliveryUnknown, ctx.Err())
	}
}
