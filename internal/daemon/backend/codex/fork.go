package codex

import (
	"context"
	"errors"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// The source is only read, never loaded as a writer.
func (d *Driver) Fork(ctx context.Context, req driver.ForkRequest) (driver.ForkResult, error) {
	return d.fork(ctx, req, "", func() error { return d.scope.Check(req.Key) })
}

func (b *binding) Fork(ctx context.Context, req driver.ForkRequest) (driver.ForkResult, error) {
	if req.Key != b.src.Key || req.CWD != b.cwd {
		return driver.ForkResult{}, native.ErrOwnership
	}
	// Keep this generation open through the write. Neither the live
	// event pump nor Send/Stop needs closeMu.
	b.closeMu.Lock()
	defer b.closeMu.Unlock()
	check := func() error {
		b.mu.Lock()
		closed := b.closed || b.unknown
		b.mu.Unlock()
		if closed || b.c.Err() != nil {
			return driver.ErrClosed
		}
		return b.d.scope.Check(b.src.Key)
	}
	return b.d.fork(ctx, req, b.sessionID, check)
}

// Use a short-lived process even for a live source: thread/fork loads the
// child, whose notifications and requests must not enter the source binding.
func (d *Driver) fork(ctx context.Context, req driver.ForkRequest, sessionID string, check func() error) (driver.ForkResult, error) {
	var none driver.ForkResult
	if req.CWD == "" {
		return none, native.ErrOwnership
	}
	if err := check(); err != nil {
		return none, err
	}
	var attempted bool
	out, err := meta(ctx, d, req.CWD, func(ctx context.Context, c *rpc.Client) (driver.ForkResult, error) {
		found, err := listed(ctx, c, req.Key.ID, req.CWD, false)
		if err != nil {
			return none, err
		}
		if !found {
			return none, driver.ErrNotFound
		}
		src, err := d.load(ctx, c, req.Key, req.CWD)
		if err != nil {
			return none, err
		}
		if sessionID != "" && src.header.SessionID != sessionID {
			return none, native.ErrOwnership
		}
		if !src.header.available() && src.header.Status.Type != "active" {
			return none, driver.ErrHistory
		}
		turn, number, err := src.projection.ForkPoint(req.Entry)
		if err != nil {
			return none, err
		}
		if err = check(); err != nil {
			return none, err
		}
		if req.Displayed != (driver.Span{}) && !src.projection.CoversTurn(turn, req.Displayed) {
			return none, driver.ErrHistory
		}
		if req.Validate != nil {
			if err := req.Validate(ctx, turn == src.projection.LastTurn()); err != nil {
				return none, err
			}
		}
		params := map[string]any{"threadId": req.Key.ID, "lastTurnId": turn, "excludeTurns": true}
		var reply struct {
			Thread thread
			Cwd    string
		}
		written, err := callUnique(ctx, c, "thread/fork", params, &reply)
		if remote, ok := errors.AsType[*rpc.RemoteError](err); ok && (remote.Code == -32600 || remote.Code == -32601 || remote.Code == -32602) {
			return none, driver.ErrUnavailable
		}
		attempted = written || errors.Is(err, rpc.ErrUnknown)
		if err != nil {
			return none, err
		}
		if reply.Cwd != req.CWD {
			return none, driver.ErrHistory
		}
		child := reply.Thread
		if child.check(child.ID, req.CWD) != nil || child.ID == req.Key.ID || child.SessionID == src.header.SessionID || child.ForkedFromID != req.Key.ID {
			return none, native.ErrOwnership
		}
		m, err := d.discovered(child)
		if err != nil {
			return none, err
		}
		// Retry only readback, never the creation RPC. Older servers may
		// accept unknown fields and return the entire source history.
		out := driver.ForkResult{Metadata: m, Turn: number}
		err = driver.AwaitReadback(ctx, func() error {
			dst, err := d.load(ctx, c, m.Key, req.CWD)
			if err != nil {
				return err
			}
			if dst.header.SessionID != child.SessionID || dst.header.ForkedFromID != req.Key.ID || !dst.header.available() {
				return native.ErrOwnership
			}
			if !src.projection.MatchesFork(dst.projection, turn) {
				return driver.ErrHistory
			}
			out.CopiedUsers = src.projection.CopiedUsers(dst.projection, req.TrackUsers)
			return check()
		})
		return out, err
	})
	if err == nil {
		return out, nil
	}
	if attempted {
		if errors.Is(err, context.DeadlineExceeded) {
			return none, errors.Join(driver.ErrDeliveryUnknown, context.DeadlineExceeded)
		}
		return none, errors.Join(driver.ErrDeliveryUnknown, ctx.Err())
	}
	if _, remote := errors.AsType[*rpc.RemoteError](err); remote {
		return none, driver.ErrUnavailable
	}
	return none, err
}
