//go:build linux

package daemon

import (
	"context"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Only linked into daemon.test. Install before exposing the handler.
func InstallCrashBarrier(s *Server, hit func(string)) { s.ledger = crashLedger{s.index, hit} }

// Queue a job on the source before the target's CreatedLease returns. CommitCreate
// and publication can finish independently, but the source cannot process
// the subsequent Redirect until this job returns.
func HoldCrashRedirect(s *Server, id string, key driver.NativeKey, hit func()) {
	op, err := s.index.Operation(s.ctx, id)
	if err != nil {
		panic(err)
	}
	src := s.recoveryHandle(op.LogicalID)
	if src == nil || !src.post(func() {
		for s.ctx.Err() == nil {
			if dst, err := s.index.Resolve(s.ctx, key); err == nil && s.index.CheckDelivery(s.ctx, dst.ID) == nil {
				hit()
				return
			}
			time.Sleep(time.Millisecond)
		}
	}) {
		panic("missing crash source")
	}
}

type crashLedger struct {
	*catalog.Store
	hit func(string)
}

func (l crashLedger) RegisterOperation(ctx context.Context, o catalog.Operation, fp []byte) (catalog.Operation, bool, error) {
	l.hit("before_registration")
	o, fresh, e := l.Store.RegisterOperation(ctx, o, fp)
	if e == nil && fresh {
		l.hit("registered")
	}
	return o, fresh, e
}

func (l crashLedger) AdvanceOperation(ctx context.Context, id, from, to, receipt, reason string) (catalog.Operation, error) {
	switch to {
	case "send_attempting":
		l.hit("before_permit")
	case "accepted":
		l.hit("ack_before_commit")
	case "completed":
		l.hit("terminal_before_commit")
	}
	o, err := l.Store.AdvanceOperation(ctx, id, from, to, receipt, reason)
	if err == nil {
		switch to {
		case "send_attempting":
			l.hit("permitted")
		case "accepted":
			l.hit("committed")
		case "completed":
			l.hit("completed")
		}
	}
	return o, err
}
