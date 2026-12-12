package codex

import (
	"context"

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
	return s.projection.Outcome(turnID), nil
}

func (d *Driver) AcquireIdle(ctx context.Context, key driver.NativeKey) (driver.IdleProof, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	proof, err := d.scope.AcquireIdle(key)
	if err != nil {
		return nil, err
	}
	return proof, nil
}

var _ driver.IdleProver = (*Driver)(nil)
var _ driver.TurnEvidenceReader = (*Driver)(nil)
