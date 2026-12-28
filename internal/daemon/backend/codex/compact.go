package codex

import (
	"context"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// thread/compact/start returns {}, not a turn ID. Reserve the next turn on
// the owned, drained idle thread before writing. Its events can precede the ACK.
type compactTurn struct {
	itemDone bool // event pump only
	result   chan error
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
	b.startSeen, b.startConflict = false, false
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		if b.startConflict || b.candidate != "" && errors.Is(err, driver.ErrUnavailable) {
			// A second candidate or rejection after observed execution
			// makes the control uncertain, not safe to retry.
			err = driver.ErrDeliveryUnknown
		}
		if errors.Is(err, driver.ErrDeliveryUnknown) {
			b.unknown = true
		}
		b.sending, b.compact = false, nil
		b.excluded = startExclusions{}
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
