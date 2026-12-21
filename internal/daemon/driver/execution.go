package driver

// ExecutionPolicy describes native writer semantics, not user capabilities.
// Declarations must be stable for an instance; the controller snapshots them
// for each generation. The zero value opts into no special handling.
type ExecutionPolicy struct {
	DeferNextSelection   bool // publish only after the retryable next preflight
	UnkeyedTurns         bool // pair admitted start/end edges and require independent idle proof
	PrimaryStopQueue     bool // primary file owner waits for abort and retained queue clearance
	LateTurnReceipt      bool // an interrupted send can still prove a turn ID
	DelayedHistoryStable bool // the current leaf's proof can trail settlement

	EOF                 EOFPolicy
	ParkGracefulClose   bool
	FenceCleanupFailure bool
	ResetFailureOnOpen  bool
	RetireUnwatched     bool
}

// EOFPolicy governs disposal after the binding's event stream ends.
type EOFPolicy uint8

const (
	RetainOnEOF        EOFPolicy = iota // fail and retain the writer
	ReleaseOnEOF                        // fail, then release unless already closing
	FencedReleaseOnEOF                  // fold BindingExited into EOF and fence through cleanup
)

// ExecutionPolicyProvider is optional. CheckNext and idle evidence are
// separate operations on the actual binding, not granted by a declaration.
type ExecutionPolicyProvider interface {
	ExecutionPolicy() ExecutionPolicy
}

func (i Instance) ExecutionPolicy() ExecutionPolicy {
	if p, ok := i.Driver.(ExecutionPolicyProvider); ok {
		return p.ExecutionPolicy()
	}
	return ExecutionPolicy{}
}
