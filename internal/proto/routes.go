package proto

import "github.com/yaocccc/mogu/internal/view"

const (
	MethodSessionSelectRoute     = "session.selectRoute"
	MethodSessionSubmit          = "session.submit"
	MethodSessionHandoff         = "session.handoff"
	MethodOperationsGet          = "operations.get"
	MethodOperationsAcknowledge  = "operations.acknowledge"
	MethodSessionCancelPending   = "session.cancelPending"
	MethodSessionResumePending   = "session.resumePending"
	EventSessionOperationChanged = "session.operationChanged"
)

type ModelRoute struct {
	// Speeds lists permitted next-turn overrides. SharedSpeed also permits
	// changing this instance’s default via speed.set instead of a local override.
	Speeds      []string `json:"speeds,omitempty"`
	SharedSpeed bool     `json:"sharedSpeed,omitempty"`
	RouteID     string   `json:"routeId"`
	BackendID   string   `json:"backendId"`
	BackendName string   `json:"backendName"`
	Provider    string   `json:"provider"`
	Model       string   `json:"model"`
	Name        string   `json:"name"`
	Reason      string   `json:"reason,omitempty"`
	Thinking    []string `json:"thinking,omitempty"`
	Images      bool     `json:"images"`
	Available   bool     `json:"available"`
}
type SelectRouteParams struct {
	Session                  string  `json:"session"`
	RouteID                  string  `json:"routeId"`
	Thinking                 string  `json:"thinking,omitempty"`
	ExpectedSelectionVersion *uint64 `json:"expectedSelectionVersion"`
}
type SelectionResult struct {
	SelectionVersion uint64 `json:"selectionVersion"`
}
type SubmitParams struct {
	// A local selection is frozen by this request, independent of other tabs.
	LocalRoute bool `json:"localRoute,omitempty"`
	// Handoff marks an explicit handoff draft submission carrying carried-over
	// context. Notifications omit turn.input and backends skip auto-title inference.
	Handoff  bool   `json:"handoff,omitempty"`
	Thinking string `json:"thinking,omitempty"`
	// Speed applies only to this next turn. Empty inherits backend settings.
	Speed                    string       `json:"speed,omitempty"`
	Session                  string       `json:"session"`
	RouteID                  string       `json:"routeId"`
	ExpectedSelectionVersion *uint64      `json:"expectedSelectionVersion"`
	OperationID              string       `json:"operationId"`
	Intent                   string       `json:"intent"`
	Text                     string       `json:"text"`
	Images                   []view.Image `json:"images,omitempty"`
}
type OperationRef struct {
	Session     string `json:"session,omitempty"`
	OperationID string `json:"operationId"`
}
type OperationStatus struct {
	// Seq orders the states of one operation: it never decreases as the
	// operation advances. A receiver keeps the status with the larger Seq and
	// ignores an older reply or event; 0 means the sender does not report it.
	Seq              uint64 `json:"seq,omitempty"`
	Intent           string `json:"intent,omitempty"`
	NativeReceipt    string `json:"nativeReceipt,omitempty"`
	SelectionVersion uint64 `json:"selectionVersion,omitempty"`
	OperationID      string `json:"operationId"`
	LogicalID        string `json:"logicalId"`
	State            string `json:"state"`
	RouteID          string `json:"routeId,omitempty"`
	Thinking         string `json:"thinking,omitempty"`
	Reason           string `json:"reason,omitempty"`
}

// SessionHandoffParams prepares a read-only sanitized Markdown draft targeting
// another backend instance. It never starts a destination writer, sends a
// prompt, migrates queued inputs, or mutates the source session.
type SessionHandoffParams struct {
	Session       string        `json:"session"`
	TargetBackend string        `json:"targetBackend"`
	Target        *ActionTarget `json:"target,omitempty"`
}

// SessionHandoffResult holds the prepared draft for a new independent client tab.
type SessionHandoffResult struct {
	TargetBackend string `json:"targetBackend"`
	Cwd           string `json:"cwd"`
	ProjectCwd    string `json:"projectCwd,omitempty"`
	Text          string `json:"text"`
}

// Error.Reason values of cross-instance rejection and session.handoff (Code CodeUnavailable).
const (
	HandoffRequired           = "handoff_required"
	HandoffUnsupported        = "handoff_unsupported"
	HandoffTargetUnavailable  = "handoff_target_unavailable"
	HandoffBusy               = "handoff_busy"
	HandoffEmpty              = "handoff_empty"
	HandoffUnverified         = "handoff_unverified"
	HandoffBudget             = "handoff_budget"
	HandoffCredentialMaterial = "handoff_credential_material"
	HandoffUnextractableText  = "handoff_unextractable_text"
)
