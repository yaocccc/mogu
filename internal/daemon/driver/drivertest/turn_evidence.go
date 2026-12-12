package drivertest

import (
	"context"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func (f *Fake) SetTurnEvidence(k driver.NativeKey, turnID string, outcome driver.TurnOutcome) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.sessions[k]
	if s == nil {
		return driver.ErrNotFound
	}
	if s.outcomes == nil {
		s.outcomes = make(map[string]driver.TurnOutcome)
	}
	s.outcomes[turnID] = outcome
	return nil
}
func (f *Fake) ReadTurnEvidence(ctx context.Context, k driver.NativeKey, turnID string) (driver.TurnOutcome, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return driver.NoTurnEvidence, err
	}
	s := f.sessions[k]
	if s == nil {
		return driver.NoTurnEvidence, driver.ErrNotFound
	}
	if turnID == "" {
		return driver.NoTurnEvidence, driver.ErrHistory
	}
	switch v := s.outcomes[turnID]; v {
	case driver.TurnCompleted, driver.TurnFailed, driver.TurnInterrupted, driver.TurnInProgress, driver.NoTurnEvidence:
		return v, nil
	default:
		return driver.NoTurnEvidence, driver.ErrHistory
	}
}

type idleProof struct {
	f   *Fake
	key driver.NativeKey
}

func (f *Fake) AcquireIdle(ctx context.Context, k driver.NativeKey) (driver.IdleProof, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.cfg.IdleProofError != nil {
		return nil, f.cfg.IdleProofError
	}
	s := f.sessions[k]
	if s == nil {
		return nil, driver.ErrNotFound
	}
	if s.writer != nil || s.idle != nil {
		return nil, driver.ErrBusy
	}
	s.idle = &idleProof{f, k}
	return s.idle, nil
}
func (p *idleProof) Check() error {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	if s := p.f.sessions[p.key]; s == nil || s.idle != p {
		return driver.ErrClosed
	}
	return nil
}
func (p *idleProof) Close() error {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	if s := p.f.sessions[p.key]; s != nil && s.idle == p {
		s.idle = nil
	}
	return nil
}

var _ driver.IdleProver = (*Fake)(nil)
var _ driver.TurnEvidenceReader = (*Fake)(nil)
