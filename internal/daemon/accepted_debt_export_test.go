package daemon

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
)

type onceLedger struct {
	routeLedger
	failed atomic.Bool
}

func (l *onceLedger) AdvanceOperation(ctx context.Context, id, from, to, receipt, reason string) (catalog.Operation, error) {
	if id == "write-failure" && to == "accepted" && l.failed.CompareAndSwap(false, true) {
		return catalog.Operation{}, errors.New("fixture accepted write unavailable")
	}
	return l.routeLedger.AdvanceOperation(ctx, id, from, to, receipt, reason)
}
func InstallAcceptedWriteFailure(s *Server) { s.ledger = &onceLedger{routeLedger: s.ledger} }

type checkpointFault struct {
	routeLedger
	armed atomic.Bool
}

func (l *checkpointFault) Checkpoint(ctx context.Context, g catalog.Segment, b catalog.Boundary, end uint64) error {
	if l.armed.CompareAndSwap(true, false) {
		return errors.New("checkpoint unavailable")
	}
	return l.routeLedger.Checkpoint(ctx, g, b, end)
}
func InstallCheckpointFailure(s *Server) func() {
	l := &checkpointFault{routeLedger: s.ledger}
	s.ledger = l
	return func() { l.armed.Store(true) }
}
