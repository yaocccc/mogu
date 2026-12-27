//go:build linux

package daemon

import (
	"context"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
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

func (l crashLedger) AdvanceSubmission(ctx context.Context, id, from, to, receipt, reason string, inbox catalog.InboxDisposition) (catalog.Operation, bool, error) {
	switch to {
	case "send_attempting":
		l.hit("before_permit")
	case "accepted":
		l.hit("ack_before_commit")
	case "completed":
		l.hit("terminal_before_commit")
	}
	o, changed, err := l.Store.AdvanceSubmission(ctx, id, from, to, receipt, reason, inbox)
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
	return o, changed, err
}
