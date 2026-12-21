package driver

import (
	"context"
	"encoding/json"
	"errors"
)

// Dialog describes a single actionable request. ID is an adapter-owned,
// non-reused token on this binding, NOT an untyped copy of a JSON-RPC id.
// The adapter retains the original request, method, turn/item, deadline and
// permission scope; only safe, accurate display fields leave the adapter.
// Emit ApprovalRequested and ApprovalEnded with Dialog.ID (and the same
// Source/TurnID/ItemID). The ended event needs no other Dialog fields.
// Events and their option slices must not be mutated after publication.
// Method is confirm, select, input or editor; never overload a choice with
// a broader session grant. Unsupported requests must be denied at source.
type Dialog struct {
	ID, Method, Title, Message string
	ApprovalType, Reason       string // optional approval summary, never the original command
	Question                   string // optional standalone question for plugin notification
	CanApproveOnce             bool   // supports a native one-time approval
	Form                       bool   // native input form; no approval privilege, title optional
	Internal                   bool   // internal UI; do not send plugin notifications
	Options                    []string
	Placeholder, Prefill       string
	TimeoutMS                  int // optional remaining time; adapter enforces the real deadline

	// Display is optional public JSON for enhanced client views. The adapter
	// selects safe fields; the core forwards it verbatim, never as identity,
	// authorization or input to an answer.
	Display json.RawMessage
}

// Answer names exactly the request originally shown. Exactly one payload
// is present, including an explicit false confirmation or cancellation.
type Answer struct {
	Source             Source
	ID, TurnID, ItemID string
	Value              *string
	Confirmed          *bool
	Cancelled          bool
	ApproveOnce        bool // only for CanApproveOnce; the actor owns any continuing trust
}

// ErrAnswerNotWritten may be returned ONLY if definitely not written and
// the exact original request remains pending. An explicit new client answer
// is then allowed. Ambiguous errors are never retried. In all cases the
// responder must revalidate source, request token, scope and expiry before
// writing and atomically exclude native withdrawal and competing answers.
var ErrAnswerNotWritten = errors.New("answer not written and request still pending")

type Responder interface {
	Answer(context.Context, Answer) error
}
