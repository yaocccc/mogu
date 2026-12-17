package daemon

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
)

func InstallAcceptedWriteFailure(s *Server) { InstallReviewFault(s, "write-failure", "accepted") }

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
