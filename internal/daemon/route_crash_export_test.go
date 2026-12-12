//go:build linux

package daemon

import (
	"context"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Only linked into daemon.test. Install before exposing the handler.
func InstallCrashBarrier(s *Server, hit func(string)) { s.ledger = crashLedger{s.index, hit} }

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
func (l crashLedger) BeginCreate(ctx context.Context, i catalog.Intent) (catalog.CreateDecision, error) {
	d, e := l.Store.BeginCreate(ctx, i)
	if e == nil && d.Dispatch {
		l.hit("creation_reserved")
	}
	return d, e
}
func (l crashLedger) CommitCreate(ctx context.Context, id, instance string, m driver.Metadata) (catalog.Logical, error) {
	l.hit("identity_before_bind")
	v, e := l.Store.CommitCreate(ctx, id, instance, m)
	if e == nil {
		l.hit("bound")
	}
	return v, e
}
func (l crashLedger) BeginTransfer(ctx context.Context, p catalog.TransferPlan) error {
	l.hit("before_permit")
	e := l.Store.BeginTransfer(ctx, p)
	if e == nil {
		l.hit("permitted")
	}
	return e
}
func (l crashLedger) CommitHandoff(ctx context.Context, id string, k driver.NativeKey, r, m string) error {
	l.hit("ack_before_commit")
	e := l.Store.CommitHandoff(ctx, id, k, r, m)
	if e == nil {
		l.hit("committed")
	}
	return e
}
func (l crashLedger) Checkpoint(ctx context.Context, g catalog.Segment, b catalog.Boundary, end uint64) error {
	l.hit("terminal_before_checkpoint")
	return l.Store.Checkpoint(ctx, g, b, end)
}
