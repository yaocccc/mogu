package daemon

import (
	"context"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// One serial pass over the startup snapshot. An unavailable driver cannot
// block the server from accepting clients; normal open can retry later.
func (s *Server) recoverInbox(receipts []catalog.Operation) {
	for _, op := range receipts {
		if s.ctx.Err() != nil {
			return
		}
		ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
		s.recoverInboxReceipt(ctx, op)
		cancel()
	}
}

func (s *Server) recoverInboxReceipt(ctx context.Context, op catalog.Operation) {
	release, err := s.reserveLogicalOpen(ctx, op.LogicalID)
	if err != nil {
		return
	}
	defer release()
	if s.recoveryHandle(op.LogicalID) != nil {
		return // the actor now owns reconciliation
	}
	ev := s.inspectIdleTurns(ctx, op.LogicalID, nil, &op)
	if ev == nil {
		return
	}
	// Discovery never declares an in-progress or unobserved turn interrupted.
	switch ev.outcomes[op.ID] {
	case driver.TurnCompleted, driver.TurnFailed:
		s.commitIdleTurns(ctx, ev)
	default:
		ev.proof.Close()
	}
}
