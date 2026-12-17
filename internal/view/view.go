// Package view is the display model shared by the daemon (which produces it)
// and every client (which only renders it). It is plain data: no I/O, no Pi
// protocol knowledge, no dependency on daemon or client packages.
//
// JSON field names are part of the wire contract (see package proto).
package view

import (
	"encoding/json"
	"slices"
	"time"
)

type ModelInfo struct {
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	Provider      string `json:"provider,omitempty"`
	BaseURL       string `json:"baseUrl,omitempty"`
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

// PlanQuota contains presentation data for a daemon-host subscription window.
// InstanceID and Provider relate it to an Account. Item identifies the
// window within that provider, independently of its current values.
type PlanQuota struct {
	InstanceID       string   `json:"instanceId,omitempty"`
	Provider         string   `json:"provider,omitempty"`
	Item             string   `json:"item,omitempty"`
	Label            string   `json:"label"`
	Short            string   `json:"short,omitempty"`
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

// PlanStep is neutral, read-only checklist presentation data.
type PlanStep struct {
	ID     string `json:"id"`
	Goal   string `json:"goal"`
	Status string `json:"status"`
}

// Working is the live statistics of the current (or last) run of a session.
type Working struct {
	Active  bool      `json:"active"`
	Present bool      `json:"present"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended"`
	Turn    int       `json:"turn"`
	Input   float64   `json:"input"`
	Output  float64   `json:"output"`
}

// Item is one display block of a transcript. IDs remain stable while
// tools/messages stream, so a client may key caches and folds by ID.
//
// Role is one of the daemon projection's block roles (for example "user",
// "assistant", "thinking", "tool", "bash", "compaction", "custom"); clients
// must render unknown roles with a generic fallback.
type Item struct {
	Source        string       `json:"source,omitempty"`
	SegmentID     string       `json:"segmentId,omitempty"`
	HistoryGap    string       `json:"historyGap,omitempty"`
	DeferredBytes int          `json:"deferredBytes,omitempty"` // size of original JSON when a paged transcript omits the payload
	ID            string       `json:"id"`
	Role          string       `json:"role"`
	Text          string       `json:"text,omitempty"`
	Thinking      string       `json:"thinking,omitempty"`
	ToolID        string       `json:"toolId,omitempty"`
	ToolName      string       `json:"toolName,omitempty"`
	Display       *ToolDisplay `json:"display,omitempty"`
	// ToolSummary marks a completed tool with only an argument hint and
	// output preview (Text). Unlike DeferredBytes, load only on user action.
	ToolSummary bool   `json:"toolSummary,omitempty"`
	ToolHint    string `json:"toolHint,omitempty"`
	// Tool Arguments and Details are raw native payloads. On a segmented
	// leading user/history_gap item Details may instead be daemon-authored
	// SegmentDetails; a tool cannot issue a handoff disclosure.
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

	// Frozen payload versions let renderers key caches without copying or
	// re-hashing large JSON on every layout. They are never serialized.
	layoutArgs, layoutDetails *string
}

// Freeze records the current JSON payloads as immutable layout versions. Call
// it once after an Item is decoded or replaced; the RawMessages must not be
// mutated afterwards.
func (i *Item) Freeze() {
	i.layoutArgs, i.layoutDetails = freezeJSON(i.Arguments), freezeJSON(i.Details)
}

func freezeJSON(raw json.RawMessage) *string {
	if len(raw) == 0 {
		return nil
	}
	s := string(raw)
	return &s
}

// LayoutSnapshot returns a copy safe to hand to a background layout job. Frozen
// payloads are shared by reference; unfrozen ones are cloned. Display is
// immutable from decode onward: its pointer is also its layout version.
func (i Item) LayoutSnapshot() Item {
	if i.layoutArgs != nil {
		i.Arguments = nil
	} else {
		i.Arguments = slices.Clone(i.Arguments)
	}
	if i.layoutDetails != nil {
		i.Details = nil
	} else {
		i.Details = slices.Clone(i.Details)
	}
	i.Images = slices.Clone(i.Images)
	if i.Compaction != nil {
		metrics := *i.Compaction
		i.Compaction = &metrics
	}
	return i
}

// LayoutJSONKeys shares the same frozen keys between live and background
// layouts. Only unfrozen items need a byte comparison with the previous key.
func (i Item) LayoutJSONKeys(prevArgs, prevDetails string) (string, string) {
	key := func(raw json.RawMessage, frozen *string, previous string) string {
		if frozen != nil {
			return *frozen
		}
		if string(raw) == previous {
			return previous
		}
		return string(raw)
	}
	return key(i.Arguments, i.layoutArgs, prevArgs), key(i.Details, i.layoutDetails, prevDetails)
}

// MaterializeLayoutJSON thaws the frozen fields of a layout snapshot so a
// renderer may read (or retain) the bytes without touching the live Item.
func (i Item) MaterializeLayoutJSON() Item {
	if i.Arguments == nil && i.layoutArgs != nil {
		i.Arguments = json.RawMessage(*i.layoutArgs)
	}
	if i.Details == nil && i.layoutDetails != nil {
		i.Details = json.RawMessage(*i.layoutDetails)
	}
	return i
}
