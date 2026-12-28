package codex

import (
	"context"
	"sync/atomic"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func (d *Driver) ReadTurnEvidence(ctx context.Context, key driver.NativeKey, turnID string) (driver.TurnOutcome, error) {
	if !valid(turnID) {
		return driver.NoTurnEvidence, driver.ErrHistory
	}
	// Use the same identity, unique-ID and complete snapshot checks as a
	// cold history read, including the double pass on paginated threads.
	s, err := d.read(ctx, key)
	if err != nil {
		return driver.NoTurnEvidence, err
	}
	out, _ := s.projection.Outcome(turnID)
	return out, nil
}

func (d *Driver) AcquireIdle(ctx context.Context, key driver.NativeKey) (driver.IdleProof, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := d.scope.Check(key); err != nil {
		return nil, err
	}
	return &idleProof{scope: d.scope, key: key}, nil
}

// The daemon checks local writer state. Recheck the pinned storage and
// thread key at commit, without claiming the thread or starting a process.
type idleProof struct {
	scope  native.Scope
	key    driver.NativeKey
	closed atomic.Bool
}

func (p *idleProof) Check() error {
	if p.closed.Load() {
		return driver.ErrClosed
	}
	return p.scope.Check(p.key)
}

func (p *idleProof) Close() error {
	p.closed.Store(true)
	return nil
}

var _ driver.IdleProver = (*Driver)(nil)
var _ driver.TurnEvidenceReader = (*Driver)(nil)
