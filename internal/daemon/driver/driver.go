// Package driver defines the native execution and read-only contracts used by
// Mogu's backend adapters. It knows nothing about actor handles, wire messages,
// on-disk indexes or any one backend's RPCs.
package driver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/mcp"
)

var (
	ErrNotFound = errors.New("native session not found")
	ErrBusy     = errors.New("native writer already held")
	ErrClosed   = errors.New("binding closed")
	// ErrCreateNotWritten is positive evidence from Open that no native
	// creation was attempted. A timeout or missing reply alone cannot prove it.
	ErrCreateNotWritten = errors.New("native creation not written")
	// ErrDeliveryUnknown marks the loss of a definitive reply after a possible
	// native write. Preserve the underlying cancellation/transport error too.
	ErrDeliveryUnknown = errors.New("native delivery unknown")
	ErrHistory         = errors.New("native history boundary cannot be verified")
	ErrPreparation     = errors.New("writer preparation failed")
)

// NativeKey identifies storage, not a configured instance or a display name.
type NativeKey struct{ Kind, Namespace, ID, Discriminator string }
type Model struct{ Provider, ID, Name string }

// RouteModel describes a selectable native model. Absent input capabilities
// are unknown and cannot authorize sending an image or a thinking override.
type RouteModel struct {
	SpeedTiers map[string]string // public level -> native service tier
	Model
	Thinking []string
	Images   bool
}

// LiveCatalog is an optional Binding capability that queries selectable models
// from an already-owned binding without starting a process. When implemented,
// live model checks use LiveModels exclusively and never fall back to cold
// Driver.Models on failure. When omitted, live checks fall back to Driver.Models.
type LiveCatalog interface {
	LiveModels(context.Context, *ModelList) ([]RouteModel, error)
}

// LiveCatalogContext is an optional Driver hook for adding a snapshot of
// the displayed model to a live probe. Preserve cancellation and deadlines.
// The hint must never replace native identity or settings verification.
type LiveCatalogContext interface {
	CatalogContext(context.Context, Model) context.Context
}

type Metadata struct {
	Key NativeKey
	CWD string
}

// ValidMetadataCWD checks the raw identity before any path cleaning.
// Native histories may legitimately have an empty or relative CWD.
func ValidMetadataCWD(cwd string) bool {
	return len(cwd) <= 32768 && utf8.ValidString(cwd) && !strings.ContainsRune(cwd, 0)
}

type Page struct {
	Entries []Metadata
	Next    string
}

// Span selects (After, Through] on a native parent chain. Empty Through
// selects the current leaf. Cursors here are stable IDs, not page tokens.
// Fingerprint, when nonempty, authenticates the prefix through a fixed Through.
type Span struct{ After, Through, Fingerprint string }
type Record struct{ ID, Parent, Role, Text string }
type History struct {
	Records              []Record
	Through, Fingerprint string
	CWD                  string
	// Native context may have discarded part of this prefix despite readable history.
	Compacted bool
}
type HistoryReader interface {
	ReadHistory(context.Context, NativeKey, Span) (History, error)
}

// PublicHistory authorizes only branch-authenticated conversation text.
// The Markdown formatter masks credential values before copying any text.
type PublicHistory interface {
	PublicRecord(NativeKey, Record) bool
}

type LiveHistoryReader interface {
	ReadLiveHistory(context.Context, string) (History, error)
}
type Driver interface {
	HistoryReader
	// Namespace returns the stable native storage scope used in NativeKey.Namespace
	// and route hashing. Writable backends must return a non-empty namespace.
	Namespace() string
	Models(ctx context.Context, cwd string) ([]RouteModel, error)
	Discover(ctx context.Context, cursor string) (Page, error)
	// On failure the adapter attempts cleanup. Return a non-nil Binding
	// only if cleanup is still owed: its caller must retry Close. Source
	// may identify an authenticated cleanup scope, never a live writer.
	Open(context.Context, OpenRequest) (Binding, error)
}

// MutationFencer reports a storage veto independent of runtime release.
// A clean resource close cannot revoke an earlier mutation fence.
type MutationFencer interface {
	MutationFenced(NativeKey) bool
}

// DraftStore authenticates a new draft against its creation response and
// canonical working directory. Discovery alone cannot authorize either call.
type DraftStore interface {
	// InspectDraft verifies disk identity; only a stopped writer can
	// use the storage tip to decide publication.
	InspectDraft(context.Context, NativeKey, string) (Metadata, bool, error)
	// A live writer must independently prove its selected native leaf.
	InspectDraftLeaf(context.Context, NativeKey, string, string) (Metadata, bool, error)
	// DiscardEmptyDraft requires a confirmed writer shutdown and no pending delivery.
	DiscardEmptyDraft(context.Context, NativeKey, string) error
}

type OpenRequest struct {
	// DisabledTools is the instance's saved exclusion list at writer startup.
	DisabledTools []string
	CWD           string
	Resume        *NativeKey
	// CreatePath is a trusted, adapter-reserved relative locator, never a client path.
	CreatePath string
	// RecordLease optionally records the selected storage identity before
	// launching a fresh writer at CreatePath. An error aborts the open.
	RecordLease func(tag string) error
	// CheckDiscard guards disposal after a confirmed, rejected fresh open.
	CheckDiscard func() error
	Epoch        uint64
	// Initial settings requested at creation, before the writer is published.
	InitialModel    Model
	InitialThinking string
	// NewToolUsage optionally creates an in-process observer per run.
	NewToolUsage func() ToolUsageObserver
	// MCPTools are additional local tools available to this writer.
	MCPTools []string
	// IssueMCP optionally authorizes a writer's MCP grant. The adapter
	// must revoke on launch failure, exit and close, never reuse a grant.
	IssueMCP func(mcp.Grant) (endpoint, token string, revoke func(), err error)
}

// ToolUsageObserver consumes named tool details, not native event envelopes.
type ToolUsageObserver interface {
	ApplyToolDetails(name, callID string, details json.RawMessage)
	Totals() (input, output float64)
}

type Source struct {
	Key   NativeKey
	Epoch uint64
}
type Image struct{ MIMEType, Data string }
type Input struct {
	Speed                                                string
	OperationID, Text, Model, Provider, Thinking, Intent string
	Images                                               []Image
	// Optional witness after the adapter verifies the requested model and
	// actual effort on the current binding, before writing the prompt.
	ConfirmSettings func(ctx context.Context, thinking string) error
}

// Delivery is the strength of the adapter's evidence, not an instruction to
// retry. Zero is deliberately uncertain. An error alone (including timeout or
// cancellation) never establishes that a write did not reach native storage.
type Delivery uint8

const (
	Unknown Delivery = iota
	NotWritten
	Rejected
	Accepted
)

// Disposition describes what the backend did with an accepted input.
type Disposition string

const (
	Started Disposition = "started" // belongs to a new or running turn
	Handled Disposition = "handled" // completed without a turn
)

// ValidReceiptToken checks the ledger's opaque ID alphabet, excluding prose
// and JSON. Empty means absent; whether a turn ID is required depends on
// the disposition and the binding's execution policy.
func ValidReceiptToken(s string) bool {
	if len(s) > 1024 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_:-./+@=", r)) {
			return false
		}
	}
	return true
}

// Receipt carries the adapter's delivery evidence for one Send call.
// When State == Accepted and Disposition == Started, keyed backends (default
// ExecutionPolicy{UnkeyedTurns: false}) must return a non-empty TurnID matching
// TurnEnded.TurnID; unkeyed backends (UnkeyedTurns: true) may leave TurnID empty
// only when pairing admitted TurnStarted/TurnEnded edges and implementing IdleChecker.
// With SpontaneousRuns every receipt must omit TurnID: lifecycle IDs are for
// display only, not native request correlation.
type Receipt struct {
	State             Delivery
	Disposition       Disposition
	TurnID, MessageID string
	AckID             string // correlated native acknowledgement when a backend has no turn ID
}

// Event source is fixed at acquisition. Consumers must still filter by source,
// sequence and turn when processing buffered events after a writer is replaced.
type EventKind string

const (
	IdentityReady     EventKind = "identityReady" // Text may carry the initial native name
	NameUpdated       EventKind = "nameUpdated"   // Text is display metadata, not a turn event
	TurnStarted       EventKind = "turnStarted"
	UserUpdated       EventKind = "userUpdated"
	MessageUpdated    EventKind = "messageUpdated"
	ToolUpdated       EventKind = "toolUpdated"
	StateUpdated      EventKind = "stateUpdated" // State carries display state changes
	ApprovalRequested EventKind = "approvalRequested"
	ApprovalEnded     EventKind = "approvalEnded"
	StatsUpdated      EventKind = "statsUpdated"
	TurnEnded         EventKind = "turnEnded"
	HistoryStable     EventKind = "historyStable"
	TurnDiagnostic    EventKind = "turnDiagnostic" // not terminal evidence and not a binding failure
	BindingError      EventKind = "error"
	BindingExited     EventKind = "exit"
)

// DisplayUpdate contains only typed, native-attributed output for this event's
// source and turn. Item events describe cumulative presentation, not history or
// a receipt. Missing attribution must leave Display nil (never forward an echo).
// Token fields are native snapshots, never additive deltas. User images
// are validated inline data only, never paths.
type DisplayUpdate struct {
	ToolName, Command, Model     string
	Arguments, Details           json.RawMessage // projected tool fields only, never a native envelope
	Finished, Failed             bool
	DisplayOnly                  bool // synthetic tool presentation without a callable tool ID
	ContextTokens, ContextWindow *int
	InputTokens, OutputTokens    *int
	// ModelCalls counts completed model calls within this native turn.
	// When present, OutputTokens covers those calls, not the whole thread.
	ModelCalls int
	Images     []Image
}

type Event struct {
	Source                            Source
	Seq                               uint64
	Kind                              EventKind
	TurnID, OperationID, ItemID, Text string
	FallbackName                      bool // Native display hint; never supersedes an alias
	// For SpontaneousRuns, the most recent primary operation whose write
	// could have caused this TurnStarted. A lower bound, not an ACK or key.
	AfterPrompt string
	// Outcome is the structured terminal verdict at TurnEnded (TurnCompleted,
	// TurnFailed, TurnInterrupted, or NoTurnEvidence when evidence is
	// insufficient). Text is display/diagnostic metadata only and never decides
	// turn success or failure.
	Outcome            TurnOutcome
	HistoryFingerprint string  // optional verified prefix for HistoryStable
	Dialog             *Dialog // ApprovalRequested / ApprovalEnded only
	Display            *DisplayUpdate
	// Live and State are display snapshots, never delivery receipts or
	// evidence of native acceptance. Nil leaves the snapshot unchanged.
	Live  *LiveFrame
	State *StateUpdate
	Usage *RequestUsage // optional on StateUpdated, scoped by OperationID
}

// WriteBarrier is an optional Binding capability. SendWritten closes a non-nil
// written channel once the native write attempt is complete (or ruled out),
// before waiting for its acknowledgement. The signal orders later writes;
// it is not a delivery receipt. A nil channel is equivalent to ordinary Send.
type WriteBarrier interface {
	SendWritten(ctx context.Context, in Input, written chan<- struct{}) (Receipt, error)
}

type Binding interface {
	Source() Source
	// Send waits for native evidence or an error. Call outside the actor. On
	// error, Receipt.State distinguishes definitely not written / rejected
	// from unknown delivery. Implementations must not replay unknown sends.
	Send(context.Context, Input) (Receipt, error)
	// Stop requests interruption; it does not relinquish the writer.
	Stop(context.Context) error
	Events() <-chan Event
	// Close releases ownership, interrupts pending calls and ends Events.
	// Until BindingReleased reports success, a later Close must retry
	// cleanup. Repeated calls must never affect a replacement writer.
	Close() error
}

// BindingReleased reports physical release only, not a clean storage verdict.
// A wrapped or joined error is not positive evidence of reaping.
func BindingReleased(err error) bool {
	return err == nil || err == ErrUnconfirmedExit
}
