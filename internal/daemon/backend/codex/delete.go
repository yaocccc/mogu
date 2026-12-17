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

type DeletionMode uint8

const (
	DeleteExisting DeletionMode = iota
	DeleteOrConfirmMissing
	ConfirmMissingOnly
)

// A cold server can report "not loaded" for a missing thread. Verify absence
// in both native catalogs without narrowing the search to the indexed cwd.
// Neither a generic invalid request nor ErrNotFound is sufficient evidence.
func (d *Driver) confirmMissing(ctx context.Context, c *rpc.Client, k driver.NativeKey, readErr error) error {
	if readErr == nil {
		return native.ErrOwnership
	}
	if remote, ok := errors.AsType[*rpc.RemoteError](readErr); !ok || !remote.ThreadNotLoaded {
		return fmt.Errorf("Codex thread/read before deletion: %w", readErr)
	}
	for _, archived := range []bool{false, true} {
		if err := excludeThread(ctx, c, k.ID, archived); err != nil {
			return fmt.Errorf("Codex thread/list before deletion: %w", err)
		}
	}
	return d.scope.Check(k)
}

func excludeThread(ctx context.Context, c *rpc.Client, id string, archived bool) error {
	seen := map[string]bool{}
	return verifiedPages(ctx, c, "thread/list", listFilter(archived), func(t struct{ ID string }) error {
		if t.ID == id {
			return native.ErrOwnership
		}
		if !valid(t.ID) || seen[t.ID] || len(seen) >= 100000 {
			return rpc.ErrProtocol
		}
		seen[t.ID] = true
		return nil
	})
}

// WithDeletion validates the thread without loading or resuming it. The
// callback may prepare other members before invoking remove.
func (d *Driver) WithDeletion(ctx context.Context, k driver.NativeKey, cwd string, mode DeletionMode, run func(remove func() error) error) (err error) {
	if cwd == "" {
		return native.ErrOwnership
	}
	if err := d.scope.Check(k); err != nil {
		return err
	}
	c, err := d.start(ctx, "", false)
	if c != nil {
		defer func() { err = errors.Join(err, c.Close()) }()
	}
	if err != nil {
		return fmt.Errorf("Codex initialize: %w", err)
	}
	go rejectRequests(ctx, c)
	_, h, err := readThread(ctx, c, k.ID, cwd, false)
	if mode == ConfirmMissingOnly || mode == DeleteOrConfirmMissing && err != nil {
		if err := d.confirmMissing(ctx, c, k, err); err != nil {
			return err
		}
		// Never switch to a destructive RPC if the thread reappears.
		return run(func() error {
			_, _, err := readThread(ctx, c, k.ID, cwd, false)
			return d.confirmMissing(ctx, c, k, err)
		})
	}
	if err != nil {
		return fmt.Errorf("Codex thread/read before deletion: %w", err)
	}
	if !h.available() {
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
		if !current.available() {
			return driver.ErrBusy
		}
		if err := d.scope.Check(k); err != nil {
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
