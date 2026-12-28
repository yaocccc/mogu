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

// OwnsDeletionKey checks the exact native identity before offering a hint.
// WithDeletion repeats the check at mutation time.
func (d *Driver) OwnsDeletionKey(k driver.NativeKey) bool { return d.scope.Check(k) == nil }

// WithDeletion validates the thread without loading or resuming it.
func (d *Driver) WithDeletion(ctx context.Context, k driver.NativeKey, cwd string, mode driver.DeletionMode, run driver.RunDeletion) error {
	return d.WithDeletionRevision(ctx, k, cwd, mode, func(remove func() error, missing bool, _ string) error {
		return run(remove, missing)
	})
}

func (t thread) deletionRevision() string {
	return fmt.Sprintf("%s:%d", t.SessionID, t.UpdatedAt)
}

// WithDeletionRevision exposes the same opaque revision checked immediately
// before removal, without retaining an app-server across group members.
func (d *Driver) WithDeletionRevision(ctx context.Context, k driver.NativeKey, cwd string, mode driver.DeletionMode, run func(func() error, bool, string) error) (err error) {
	if cwd == "" {
		return native.ErrOwnership
	}
	if err := d.scope.Check(k); err != nil {
		return err
	}
	c, err := d.start(ctx, "")
	if c != nil {
		defer func() { err = errors.Join(err, c.Close()) }()
	}
	if err != nil {
		return fmt.Errorf("Codex initialize: %w", err)
	}
	go rejectRequests(ctx, c)
	_, h, err := readThread(ctx, c, k.ID, cwd, false)
	if mode == driver.ConfirmMissingOnly || mode == driver.DeleteOrConfirmMissing && err != nil {
		if err := d.confirmMissing(ctx, c, k, err); err != nil {
			return err
		}
		// Never switch to a destructive RPC if the thread reappears.
		return run(func() error {
			_, _, err := readThread(ctx, c, k.ID, cwd, false)
			return d.confirmMissing(ctx, c, k, err)
		}, true, "")
	}
	if err != nil {
		return fmt.Errorf("Codex thread/read before deletion: %w", err)
	}
	if !h.available() {
		return driver.ErrBusy
	}
	revision := h.deletionRevision()
	return run(func() error {
		// Recheck the exact revision before the only destructive RPC.
		_, current, err := readThread(ctx, c, k.ID, cwd, false)
		if err != nil {
			return fmt.Errorf("Codex thread/read before deletion: %w", err)
		}
		if current.deletionRevision() != revision {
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
			return driver.ErrDeleteUnsupported
		case -32602:
			if remote.ThreadReferenced {
				return driver.ErrThreadReferenced
			}
		case -32603:
			// A storage failure can follow native file removal but precede
			// the final state update. Never treat it as a safe negative.
			return driver.ErrDeliveryUnknown
		}
		return fmt.Errorf("Codex thread/delete: %w", err)
	}, false, revision)
}
