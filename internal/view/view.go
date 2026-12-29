// Package view is the display model shared by the daemon (which produces it)
// and every client (which only renders it). It is plain data: no I/O, no Pi
// protocol knowledge, no dependency on daemon or client packages.
//
// JSON field names are part of the wire contract (see package proto).
package view

import (
	"encoding/json"
	"time"
	"unicode"
)

// MessageTitle derives a single-line title from the first user message.
// The 100-rune limit includes the ellipsis and does not apply to names.
func MessageTitle(text string) string {
	var chars [100]rune
	n := 0
	space := false
	for _, r := range text {
		if unicode.IsSpace(r) {
			space = n > 0
			continue
		}
		if space && n < len(chars) {
			chars[n] = ' '
			n++
			space = false
		}
		if n == len(chars) {
			chars[n-1] = '…'
			break
		}
		chars[n] = r
		n++
	}
	return string(chars[:n])
}

type ModelInfo struct {
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	Provider      string `json:"provider,omitempty"`
	ContextWindow int    `json:"contextWindow,omitempty"`
}

type Stats struct {
	UserMessages      int      `json:"userMessages"`
	AssistantMessages int      `json:"assistantMessages"`
	ToolResults       int      `json:"toolResults"`
	ToolCalls         int      `json:"toolCalls"`
	TotalMessages     int      `json:"totalMessages"`
	Input             int      `json:"input"`
	Output            int      `json:"output"`
	CacheRead         int      `json:"cacheRead"`
	CacheWrite        int      `json:"cacheWrite"`
	Total             int      `json:"total"`
	Cost              float64  `json:"cost"`
	HasCost           bool     `json:"hasCost"`
	ContextTokens     *int     `json:"contextTokens,omitempty"`
	ContextPercent    *float64 `json:"contextPercent,omitempty"`
	ContextWindow     int      `json:"contextWindow"`
}

// Image carries attachment bytes (base64) for explicit preview or submission.
type Image struct {
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}

// CompactionMetrics are content estimates, not billed usage.
type CompactionMetrics struct {
	BeforeTokens int `json:"beforeTokens"`
	AfterTokens  int `json:"afterTokens"`
}

// GitStatus summarizes the work tree of a directory on the daemon host.
// Branch is the branch name, or a short commit hash when HEAD is detached.
type GitStatus struct {
	Branch       string `json:"branch"`
	Staged       int    `json:"staged,omitempty"`
	Modified     int    `json:"modified,omitempty"`
	Untracked    int    `json:"untracked,omitempty"`
	Conflicts    int    `json:"conflicts,omitempty"`
	Truncated    bool   `json:"truncated,omitempty"`
	ChangedFiles int    `json:"changedFiles,omitempty"`
	AddedLines   int    `json:"addedLines,omitempty"`
	DeletedLines int    `json:"deletedLines,omitempty"`
	LinesKnown   bool   `json:"linesKnown,omitempty"`
}

// BackendIdentity describes presentation-only visual metadata for one backend
// instance on a daemon. Short is compact terminal text; Logo is a trusted
// symbolic Web SVG asset reference. They are independent presentation fields.
type BackendIdentity struct {
	Name  string `json:"name,omitempty"`
	Short string `json:"short,omitempty"`
	Logo  string `json:"logo,omitempty"`
}

// PlanQuota contains presentation data for a daemon-host subscription window.
// InstanceID and Provider relate it to an Account. Item identifies the
// window within that provider, independently of its current values.
type PlanQuota struct {
	InstanceID       string   `json:"instanceId,omitempty"`
	Provider         string   `json:"provider,omitempty"`
	Item             string   `json:"item,omitempty"`
	Label            string   `json:"label"`
	Short            string   `json:"short,omitempty"`
	Logo             string   `json:"logo,omitempty"`
	WindowMinutes    int64    `json:"windowMinutes,omitempty"` // omitted if unknown or not a window
	RemainingPercent *float64 `json:"remainingPercent,omitempty"`
	ResetAt          int64    `json:"resetAt,omitempty"` // Unix milliseconds
	Credits          *float64 `json:"credits,omitempty"`
	UnlimitedCredits bool     `json:"unlimitedCredits,omitempty"`
}

// Account is the public identity of one provider login in a backend
// instance. Type is "oauth" or "api_key"; Username is an optional display
// name or email. It never carries credentials or account IDs.
type Account struct {
	InstanceID string `json:"instanceId"`
	Driver     string `json:"driver"`
	Provider   string `json:"provider"`
	Type       string `json:"type"`
	Username   string `json:"username,omitempty"`
}

// Working is the live statistics of the current (or last) run of a session.
type Working struct {
	Active   bool      `json:"active"`
	Present  bool      `json:"present"`
	LineOnly bool      `json:"lineOnly,omitempty"` // Run metrics cannot be attributed to a transcript item.
	Started  time.Time `json:"started"`
	Ended    time.Time `json:"ended"`
	Turn     int       `json:"turn"` // Zero means the model call count is unknown.
	Input    float64   `json:"input"`
	Output   float64   `json:"output"`
}

// Item is one display block of a transcript. IDs remain stable while
// tools/messages stream, so a client may key caches and folds by ID.
//
// Role is one of the daemon projection's block roles (for example "user",
// "assistant", "thinking", "tool", "bash", "compaction", "custom"); clients
// must render unknown roles with a generic fallback.
type Item struct {
	Source        string       `json:"source,omitempty"`
	DeferredBytes int          `json:"deferredBytes,omitempty"` // size of original JSON when a paged transcript omits the payload
	ID            string       `json:"id"`
	Role          string       `json:"role"`
	OperationID   string       `json:"operationId,omitempty"` // transient user echo hint, never a delivery receipt
	Text          string       `json:"text,omitempty"`
	Thinking      string       `json:"thinking,omitempty"`
	ToolID        string       `json:"toolId,omitempty"`
	ToolName      string       `json:"toolName,omitempty"`
	Display       *ToolDisplay `json:"display,omitempty"`
	// ToolSummary marks a completed tool with only an argument hint and
	// output preview (Text). Unlike DeferredBytes, load only on user action.
	ToolSummary bool   `json:"toolSummary,omitempty"`
	ToolHint    string `json:"toolHint,omitempty"`
	// Tool Arguments and Details are raw native payloads.
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Details   json.RawMessage `json:"details,omitempty"`
	Images    []Image         `json:"images,omitempty"`
	// EstimatedTokens counts historical call/result payload, not billed usage.
	EstimatedTokens int                `json:"estimatedTokens,omitempty"`
	Compaction      *CompactionMetrics `json:"compaction,omitempty"`
	// MessageIndex is the 1-based full-branch record ordinal shared by a
	// message's blocks; zero means output not yet attributable to a record.
	MessageIndex int  `json:"messageIndex,omitempty"`
	Running      bool `json:"running,omitempty"`
	Error        bool `json:"error,omitempty"`
	HasResult    bool `json:"hasResult,omitempty"`
}
