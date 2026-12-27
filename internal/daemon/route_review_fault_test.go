package daemon

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
)

type reviewFaultLedger struct {
	routeLedger
	state, id string
	failed    atomic.Bool
}

func (l *reviewFaultLedger) RegisterOperation(ctx context.Context, op catalog.Operation, body []byte) (catalog.Operation, bool, error) {
	saved, fresh, err := l.routeLedger.RegisterOperation(ctx, op, body)
	if fresh && op.ID == l.id && l.state == "registration_commit" && l.failed.CompareAndSwap(false, true) {
		return catalog.Operation{}, false, errors.New("fixture lost commit result")
	}
	return saved, fresh, err
}

func (l *reviewFaultLedger) AdvanceOperation(ctx context.Context, id, from, to, receipt, reason string) (catalog.Operation, error) {
	// An empty target selects the next generated operation ID.
	if (l.id == "" || id == l.id) && to == l.state && l.failed.CompareAndSwap(false, true) {
		return catalog.Operation{}, errors.New("fixture write failed")
	}
	return l.routeLedger.AdvanceOperation(ctx, id, from, to, receipt, reason)
}
func InstallReviewFault(s *Server, id, state string) {
	s.ledger = &reviewFaultLedger{routeLedger: s.ledger, id: id, state: state}
}

func PresentationBurst(s *Server, session string) (bool, uint64) {
	s.mu.Lock()
	h := s.handles[session]
	s.mu.Unlock()
	if h == nil {
		return false, 0
	}
	var ready bool
	var reads uint64
	done := make(chan struct{})
	if !h.post(func() {
		c := &h.routes.presentation
		ready = c.verdict != evidenceUnknown && c.read == evidenceCurrent
		n := c.reads
		for range 200 {
			h.publish()
		}
		reads = c.reads - n
		close(done)
	}) {
		return false, 0
	}
	<-done
	return ready, reads
}
