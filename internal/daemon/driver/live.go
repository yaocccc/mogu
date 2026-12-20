package driver

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/yaocccc/mogu/internal/view"
)

// ModelList holds picker metadata from the same read as the selectable
// routes. Displayed models are not permission to submit.
type ModelList struct {
	Models, Scoped []view.ModelInfo
}

// LiveFrame is an immutable, bounded, cumulative tail of the displayed run.
// Items follow message and block order. MessageIndex is 1-based within this
// tail of MessageCount messages, or zero for as yet unattributed output.
// Tool IDs stay stable across frames. Child output belongs to ParentToolID
// and must not appear as independent rows in the parent run.
type LiveFrame struct {
	Items        []view.Item
	MessageCount int
	Title        string // Default title derived from the user message.
	ParentToolID string
}

// QueueSnapshot replaces both display queues, including empty queues.
type QueueSnapshot struct {
	Steering, FollowUp []string
}

// ToolSnapshot on a successful live tool end identifies a receipt. Later
// state updates may replace only that call's details, never its result or
// permissions. The driver checks ordering before updating run usage.
type ToolSnapshot struct {
	ToolID, ToolName, BatchID string
	Revision, FinishedAt      uint64
	Details                   json.RawMessage
}

// MatchesReceipt checks the actual retained card, not just the event header.
func (s *ToolSnapshot) MatchesReceipt(frame *LiveFrame) bool {
	return frame != nil && frame.ParentToolID == "" && s.ToolID != "" && s.ToolName != "" &&
		s.BatchID != "" && s.FinishedAt == 0 && len(s.Details) != 0 &&
		slices.ContainsFunc(frame.Items, func(i view.Item) bool {
			return i.ToolID == s.ToolID && i.ToolName == s.ToolName && i.Role == "tool" &&
				i.HasResult && !i.Running && !i.Error && bytes.Equal(i.Details, s.Details)
		})
}

// PanelUpdate is an ephemeral display change from the current writer.
// A nil Lines slice removes the named widget. It never authorizes an action.
type PanelUpdate struct {
	Kind, Key, Text, Placement, Level, Code string
	Params                                  *view.NoticeParams
	Lines                                   []string
}

// StateUpdate changes display state only. Nil pointers leave fields unchanged;
// explicit empty or zero values clear them. Working and Stats are snapshots,
// not increments. Failed signals a failure without terminating the run.
type StateUpdate struct {
	Panel      *PanelUpdate
	Snapshot   *ToolSnapshot
	Queue      *QueueSnapshot
	Compacting *bool
	Working    *view.Working
	Model      *view.ModelInfo
	Thinking   *string
	Speed      *string
	Stats      *view.Stats
	Failed     bool
}
