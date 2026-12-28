package driver

import "context"

// RequestState reports the immediate dispatch outcome of a request-terminal
// prompt whose native protocol returns only a single terminal response.
type RequestState uint8

const (
	RequestUnknown    RequestState = iota // write attempted with uncertain outcome
	RequestNotWritten                     // definitely not written to native peer
	RequestRejected                       // explicitly rejected before execution
	RequestPending                        // written; final verdict arrives on Done
)

// ImmediateDelivery never treats a pending write as acceptance.
func (s RequestState) ImmediateDelivery() Delivery {
	switch s {
	case RequestNotWritten:
		return NotWritten
	case RequestRejected:
		return Rejected
	default:
		return Unknown
	}
}

// RequestUsage is a measured cumulative snapshot for one request, not a
// model-call count, delivery receipt, or delta from the last notification.
type RequestUsage struct {
	Input, Output int
}

// RequestOutcome is the single terminal verdict for one pending request.
// State == Accepted means the native peer confirmed execution and reported
// Outcome (TurnCompleted, TurnFailed, TurnInterrupted, or NoTurnEvidence).
type RequestOutcome struct {
	// AfterEventSeq orders normal settlement after this binding's already
	// emitted event prefix. Zero means no fence. Not delivery evidence.
	AfterEventSeq uint64
	State         Delivery
	Outcome       TurnOutcome
	Usage         *RequestUsage
	FinalText     string // Last nonempty assistant text, independent of live display.
	Reason        string
	Err           error
}

// RequestSubmission is returned by RequestRunner.StartRequest once the write
// attempt has completed or been ruled out (without waiting for the turn to
// finish). Done must be non-nil and receive at most one RequestOutcome iff
// State == RequestPending.
type RequestSubmission struct {
	State RequestState
	Done  <-chan RequestOutcome
}

// RequestRunner is an optional Binding capability for backends whose native
// prompt RPC does not return an early acceptance reply or native turn ID and
// instead only replies when the turn ends. StartRequest must close written (if
// non-nil) once the write attempt completes or is ruled out, and return
// RequestPending without equating the write to native acceptance. With Steer,
// a second prompt may be submitted while the first is pending. Writes remain
// serialized and each Done reports only its own request's verdict.
type RequestRunner interface {
	StartRequest(ctx context.Context, in Input, written chan<- struct{}) (RequestSubmission, error)
}
