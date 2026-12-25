package driver

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/view"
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
	Questionnaire              *view.Questionnaire // immutable, only for input/select forms
	Placeholder, Prefill       string
	TimeoutMS                  int // optional remaining time; adapter enforces the real deadline

	// Display is optional public JSON for enhanced client views. The adapter
	// selects safe fields; the core forwards it verbatim, never as identity,
	// authorization or input to an answer.
	Display json.RawMessage
}

// ValidQuestionReply checks one page transition or answer, never an approval.
func ValidQuestionReply(form *view.Questionnaire, page *int, a *view.QuestionAnswer) bool {
	if form == nil || len(form.Questions) == 0 {
		return false
	}
	if page != nil {
		maxPage := len(form.Questions)
		if len(form.Questions) == 1 {
			maxPage = 0
		}
		return a == nil && *page >= 0 && *page <= maxPage
	}
	if a == nil || form.Active < 0 || form.Active >= len(form.Questions) {
		return false
	}
	q := form.Questions[form.Active]
	if q.NoCustom && len(a.Custom) > 0 {
		return false
	}
	count := len(a.Choices) + len(a.Custom)
	if count == 0 {
		return q.Optional
	}
	if count > 64 || !q.MultiSelect && count != 1 {
		return false
	}
	for i, choice := range a.Choices {
		if !slices.Contains(q.Options, choice) || slices.Contains(a.Choices[:i], choice) {
			return false
		}
	}
	size := 0
	for i, value := range a.Custom {
		size += len(value)
		if size > 64<<10 || strings.TrimSpace(value) == "" || slices.Contains(a.Custom[:i], value) || slices.Contains(a.Choices, value) {
			return false
		}
	}
	return true
}

// Answer names exactly the request originally shown. Exactly one payload
// is present, including an explicit false confirmation or cancellation.
type Answer struct {
	Source                          Source
	ID, TurnID, OperationID, ItemID string
	Value                           *string
	Answer                          *view.QuestionAnswer
	Page                            *int
	Confirmed                       *bool
	Cancelled                       bool
	ApproveOnce                     bool // only for CanApproveOnce; the actor owns any continuing trust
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

// SteerAction requests the daemon to deliver Text into TurnID through its
// normal ledgered in-turn steer pipeline when a non-blocking dialog submits
// its final answer. Retry carries an optional refreshed dialog snapshot (for
// example, preserving a single-question draft) when the submission is
// definitely not written and restored for manual retry. Finish must be called
// once: consumed=true retires the adapter occurrence; consumed=false leaves it
// pending for manual retry.
type SteerAction struct {
	TurnID string
	Text   string
	Retry  *Dialog
	Finish func(consumed bool)
}

// ActionResponder is an optional Binding capability for non-blocking dialogs
// whose final submission produces a daemon-managed steer action rather than an
// inline server-request response.
type ActionResponder interface {
	AnswerAction(context.Context, Answer) (*SteerAction, error)
}
