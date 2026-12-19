package driver

import "github.com/yaocccc/mogu/internal/view"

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

// StateUpdate changes display state only. Nil pointers leave fields unchanged;
// explicit empty or zero values clear them. Working and Stats are snapshots,
// not increments. Failed signals a failure without terminating the run.
type StateUpdate struct {
	Queue      *QueueSnapshot
	Compacting *bool
	Working    *view.Working
	Model      *view.ModelInfo
	Thinking   *string
	Stats      *view.Stats
	Failed     bool
}
