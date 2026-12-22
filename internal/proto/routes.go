package proto

import "github.com/yaocccc/mogu/internal/view"

const (
	MethodSessionSelectRoute     = "session.selectRoute"
	MethodSessionSubmit          = "session.submit"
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
	// LiveOnly requires the current live route; never open a writer or hand off.
	LiveOnly bool `json:"liveOnly,omitempty"`
	// A local selection is frozen by this request, independent of other tabs.
	LocalRoute bool   `json:"localRoute,omitempty"`
	Thinking   string `json:"thinking,omitempty"`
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
	// LogicalID identifies the submitted session. Only the initiating tab
	// follows TargetLogicalID when the operation runs on a new session.
	TargetLogicalID string `json:"targetLogicalId,omitempty"`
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
