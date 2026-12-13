package driver

import "context"

// TurnOutcome describes native turn evidence, not a delivery receipt or an idle
// certificate. The zero value means no verified terminal evidence.
type TurnOutcome string

const (
	NoTurnEvidence  TurnOutcome = ""
	TurnCompleted   TurnOutcome = "completed"
	TurnFailed      TurnOutcome = "failed"
	TurnInterrupted TurnOutcome = "interrupted"
	TurnInProgress  TurnOutcome = "inProgress"
)

// TurnEvidenceReader performs an observation only: never open a writer,
// resume a session or resend. Use the owning instance, exact key and previously
// persisted native turn receipt. Missing turn in a verified snapshot: NoTurnEvidence,nil.
// An identified nonterminal turn is TurnInProgress,nil.
// Unreadable/unauthenticated history: NoTurnEvidence,error. A successful read
// alongside a live writer does not authorize reconciliation or release a fence.
type TurnEvidenceReader interface {
	ReadTurnEvidence(ctx context.Context, key NativeKey, turnID string) (TurnOutcome, error)
}

// IdleProver validates native storage for the exact key without starting or
// resuming a writer. The daemon checks its own writer lifecycle separately.
type IdleProver interface {
	AcquireIdle(ctx context.Context, key NativeKey) (IdleProof, error)
}

// IdleProof spans observation and commit. Check revalidates the observed
// storage identity, not the absence of external writers. Close even on discard.
type IdleProof interface {
	Check() error
	Close() error
}
