package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

var (
	ErrDeleteUnsupported = errors.New("codex thread deletion unsupported")
	ErrThreadReferenced  = errors.New("codex thread is still referenced")
)

// WithDeletion holds the same exclusive lease as resume. The callback may
// prepare other members before invoking remove. Never load or resume a thread.
func (d *Driver) WithDeletion(ctx context.Context, k driver.NativeKey, cwd string, run func(remove func() error) error) (err error) {
	if cwd == "" {
		return native.ErrOwnership
	}
	lease, err := d.scope.Acquire(k)
	if err != nil {
		return err
	}
	c, err := d.start(ctx, "")
	defer func() {
		if c != nil {
			if e := c.Close(); e != nil {
				// Leave the crash marker intact if the process may still write.
				err = errors.Join(err, e)
				return
			}
		}
		err = errors.Join(err, lease.Close())
	}()
	if err != nil {
		return fmt.Errorf("Codex initialize: %w", err)
	}
	go rejectRequests(ctx, c)
	_, h, err := readThread(ctx, c, k.ID, cwd, false)
	if err != nil {
		return fmt.Errorf("Codex thread/read before deletion: %w", err)
	}
	if h.Status.Type != "notLoaded" && h.Status.Type != "idle" {
		return driver.ErrBusy
	}
	return run(func() error {
		// Another member's validation can take time. Recheck this exact
		// thread before issuing the only destructive RPC.
		_, current, err := readThread(ctx, c, k.ID, cwd, false)
		if err != nil {
			return fmt.Errorf("Codex thread/read before deletion: %w", err)
		}
		if current.SessionID != h.SessionID || current.UpdatedAt != h.UpdatedAt {
			return native.ErrOwnership
		}
		if current.Status.Type != "notLoaded" && current.Status.Type != "idle" {
			return driver.ErrBusy
		}
		if err := lease.Check(); err != nil {
			return err
		}
		var result map[string]json.RawMessage
		_, err = c.Call(ctx, "thread/delete", map[string]string{"threadId": k.ID}, &result)
		var remote *rpc.RemoteError
		if errors.Is(err, rpc.ErrUnknown) || err == nil && result == nil {
			return driver.ErrDeliveryUnknown
		}
		if !errors.As(err, &remote) {
			return err
		}
		switch remote.Code {
		case -32601, -32600:
			return ErrDeleteUnsupported
		case -32602:
			if remote.ThreadReferenced {
				return ErrThreadReferenced
			}
		case -32603:
			// A storage failure can follow native file removal but precede
			// the final state update. Never treat it as a safe negative.
			return driver.ErrDeliveryUnknown
		}
		return fmt.Errorf("Codex thread/delete: %w", err)
	})
}
