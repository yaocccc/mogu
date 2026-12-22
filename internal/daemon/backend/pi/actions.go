package pi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/pirpc"
	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func actionWriteError(err error) error {
	if _, rejected := errors.AsType[*rpc.ResponseError](err); rejected {
		return driver.ErrUnavailable
	}
	return driver.ErrDeliveryUnknown
}

func (b *binding) actionOwner(ctx context.Context) error {
	if err := b.check(ctx); err != nil {
		return err
	}
	if current, _ := b.d.active.Load(b.src.Key); current != b {
		return driver.ErrClosed
	}
	return nil
}

// Identity verification itself waits for get_state. A reply from a retired
// writer cannot authorize a request or authenticate its result.
func (b *binding) verifyAction(ctx context.Context) error {
	if err := b.actionOwner(ctx); err != nil {
		return err
	}
	err := b.verify(ctx)
	if local := b.actionOwner(ctx); local != nil {
		return local
	}
	return safeBindingError(err)
}

// RenameLive never retries a write, even if the confirmation read fails.
func (b *binding) RenameLive(ctx context.Context, name string, check func(context.Context) error) error {
	if check == nil || !b.sending.TryLock() {
		return driver.ErrBusy
	}
	defer b.sending.Unlock()
	if err := b.verifyAction(ctx); err != nil {
		return err
	}
	if err := check(ctx); err != nil {
		return err
	}
	if err := b.actionOwner(ctx); err != nil {
		return err
	}
	if _, err := pirpc.Rename(name).Write(ctx, b.c); err != nil {
		return actionWriteError(err)
	}
	raw, err := b.guard.state(ctx)
	var state struct{ SessionName string }
	if err != nil || b.actionOwner(ctx) != nil || json.Unmarshal(raw, &state) != nil || state.SessionName != name {
		return driver.ErrDeliveryUnknown
	}
	return nil
}

func (b *binding) Commands(ctx context.Context) ([]driver.Command, error) {
	if err := b.verifyAction(ctx); err != nil {
		return nil, err
	}
	raw, err := pirpc.Commands().Write(ctx, b.c)
	if check := b.verifyAction(ctx); check != nil {
		return nil, check
	}
	if err != nil {
		return nil, safeBindingError(err)
	}
	var catalog struct{ Commands []driver.Command }
	if json.Unmarshal(raw, &catalog) != nil || catalog.Commands == nil {
		return nil, driver.ErrUnavailable
	}
	for _, c := range catalog.Commands {
		if strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.Source) == "" {
			return nil, driver.ErrUnavailable
		}
	}
	return catalog.Commands, nil
}

func (b *binding) Dequeue(ctx context.Context) (driver.QueueSnapshot, error) {
	var zero driver.QueueSnapshot
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if !b.sending.TryLock() {
		return zero, driver.ErrBusy
	}
	defer b.sending.Unlock()
	if err := b.verifyAction(ctx); err != nil {
		return zero, err
	}
	raw, err := pirpc.Dequeue().Write(ctx, b.c)
	if err != nil {
		return zero, actionWriteError(err)
	}
	q, decodeErr := pirpc.DequeueReceipt(raw)
	if err := b.verifyAction(ctx); err != nil {
		return zero, errors.Join(driver.ErrDeliveryUnknown, err)
	}
	return q, decodeErr
}

func (b *binding) CompactWritten(ctx context.Context, instructions string, written chan<- struct{}) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	// Share SendWritten's admission slot through the write, not through the
	// potentially long reply. The controller can then interrupt this operation.
	release, err := b.acquireWrite(ctx, written)
	if err != nil {
		return err
	}
	defer release()
	if err := b.verifyAction(ctx); err != nil {
		return err
	}
	_, _, err = pirpc.Compact(instructions).WriteNotified(ctx, b.c, release)
	if check := b.verifyAction(ctx); check != nil {
		return errors.Join(driver.ErrDeliveryUnknown, check)
	}
	if err != nil {
		return actionWriteError(err)
	}
	return nil
}
