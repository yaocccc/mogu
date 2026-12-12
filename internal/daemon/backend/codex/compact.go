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
	id       string // guarded by binding.mu
	itemDone bool   // event pump only
	result   chan error
}

func (b *binding) Compact(ctx context.Context) error { return b.CompactWritten(ctx, nil) }

func (b *binding) CompactWritten(ctx context.Context, written chan<- struct{}) (err error) {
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
	b.sending, b.compact, b.operation = true, c, ""
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		if c.id != "" && errors.Is(err, driver.ErrUnavailable) {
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
	w, err := b.c.CallWritten(ctx, "thread/compact/start", map[string]string{"threadId": b.src.Key.ID}, &ack, written)
	if err != nil {
		var remote *rpc.RemoteError
		if errors.As(err, &remote) && (remote.Code == -32601 || remote.Code == -32602) {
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
	case err := <-c.result:
		return err
	case <-ctx.Done():
		return errors.Join(driver.ErrDeliveryUnknown, ctx.Err())
	case <-b.c.Done():
		return errors.Join(driver.ErrDeliveryUnknown, driver.ErrClosed)
	}
}
