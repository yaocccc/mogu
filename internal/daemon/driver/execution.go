package driver

import "context"

// ExecutionPolicy describes native writer semantics, not user capabilities.
// Declarations must be stable for an instance; the controller snapshots them
// for each generation. The zero value opts into no special handling:
// duplicate HistoryStable filtering and failure reset on healthy open are
// built-in daemon rules.
type ExecutionPolicy struct {
	UnkeyedTurns    bool // pair admitted start/end edges and require independent idle proof
	SpontaneousRuns bool // requires UnkeyedTurns, unkeyed receipts and TurnWatermarker
	WaitForAbort    bool // settlement must not overtake the primary writer’s abort response
	LateTurnReceipt bool // an interrupted send can still prove a turn ID

	EOF                 EOFPolicy
	FenceCleanupFailure bool
	RetireUnwatched     bool
}

// EOFPolicy governs disposal after the binding's event stream ends.
type EOFPolicy uint8

const (
	RetainOnEOF        EOFPolicy = iota // fail and retain the writer
	ReleaseOnEOF                        // fail, then release unless already closing
	FencedReleaseOnEOF                  // fold BindingExited into EOF and fence through cleanup
)

// ExecutionPolicyProvider is optional. NextChecker and idle evidence are
// separate optional capabilities on the actual binding, not granted by a
// declaration.
type ExecutionPolicyProvider interface {
	ExecutionPolicy() ExecutionPolicy
}

// IdleChecker is an optional Binding capability that independently proves
// foreground inactivity with the native writer. Neither a terminal event nor
// an empty local queue alone is sufficient for release or unkeyed settlement.
type IdleChecker interface {
	ConfirmIdle(context.Context) (bool, error)
}

// TurnWatermarker is required for settlement with SpontaneousRuns. After
// ConfirmIdle succeeds, it covers at least the last TurnStarted or TurnEnded
// sequence at that proof, including events still buffered by the binding.
type TurnWatermarker interface {
	TurnWatermark() uint64
}

// BackgroundIdleChecker is an optional Binding capability checked after
// ConfirmIdle before releasing an idle writer. Backends whose dedicated writer
// process can still own background work after the foreground turn finishes
// must implement it and fail closed on uncertainty.
type BackgroundIdleChecker interface {
	BackgroundIdle(context.Context) (bool, error)
}

// NextChecker is an optional Binding capability providing a read-only
// preflight before an idle prompt is dispatched. ErrBusy is a definitive
// refusal before any settings or prompt write.
type NextChecker interface {
	CheckNext(context.Context) error
}

// InputRecoverer can withdraw unprocessed text after a successful
// stop. The caller fences new submissions and passes the last lifecycle
// sequence at stop admission. Omit only identified operations in exclude;
// keep anonymous slots. A newer turn must not lose its input.
//
// ClearPendingInput withdraws queued input without returning text, and only
// when every pending item is positively identified in allowed. When no input
// is pending it returns nil without mutating queues; when non-allowed,
// follow-up, or unidentifiable input remains it mutates nothing and returns
// ErrBusy.
type InputRecoverer interface {
	RecoverPendingInput(ctx context.Context, turnSeq uint64, exclude map[string]bool) (string, error)
	ClearPendingInput(ctx context.Context, turnSeq uint64, allowed map[string]bool) error
}

// TargetedStopper is an optional Binding capability that scopes StopChecked to
// the admitted operation or native turn ID. Returning ErrBusy signals that the
// target is no longer active (mapped to execution.ErrStaleOperation by the
// controller).
type TargetedStopper interface {
	StopOperation(ctx context.Context, operation, turn string) error
}

// DelegationToolProvider reports only the native tool names actually
// granted to this binding. The returned list is immutable.
type DelegationToolProvider interface {
	DelegationTools() []string
}

// InitialLeafProvider is an optional Binding capability reporting the native
// branch leaf confirmed during Open, never a claim that the branch has been
// persisted.
type InitialLeafProvider interface {
	InitialLeaf() string
}

// InitialStateProvider is an optional Binding capability exposing an immutable
// display snapshot captured during Open without waiting on backend I/O.
type InitialStateProvider interface {
	InitialState() *StateUpdate
}

func (i Instance) ExecutionPolicy() ExecutionPolicy {
	if p, ok := i.Driver.(ExecutionPolicyProvider); ok {
		return p.ExecutionPolicy()
	}
	return ExecutionPolicy{}
}
