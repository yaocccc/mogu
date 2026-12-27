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
	reported bool // event pump only
	result   chan error
}

// A late notification can still update native history after a readback
// failed. It must not answer the same control a second time.
func (c *compactTurn) finish(err error) {
	if !c.reported {
		c.reported = true
		c.result <- err
	}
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
	if err != nil || !idle || !b.localIdle() {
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
