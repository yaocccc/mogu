package codex

import (
	"context"
	"encoding/json"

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
	for _, raw := range s.header.Turns {
		var t struct{ ID, Status string }
		if err := json.Unmarshal(raw, &t); err != nil {
			return driver.NoTurnEvidence, driver.ErrHistory
		}
		if t.ID != turnID {
			continue
		}
		switch outcome := driver.TurnOutcome(t.Status); outcome {
		case driver.TurnCompleted, driver.TurnFailed, driver.TurnInterrupted, driver.TurnInProgress:
			return outcome, nil
		}
	}
	return driver.NoTurnEvidence, nil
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
