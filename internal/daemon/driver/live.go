package driver

import "github.com/yaocccc/mogu/internal/view"

// ModelList holds picker metadata from the same read as the selectable
// routes. Displayed models are not permission to submit.
type ModelList struct {
	Models, Scoped []view.ModelInfo
}

// TurnUserProvider snapshots the native user cursors of one turn in
// prompt order, including slots with no displayable preview. A binding
// without that ordering guarantee must not implement it.
type TurnUserProvider interface {
	UserCursors(turn string) []string
}

// LiveFrame is an immutable, bounded, cumulative tail of the displayed run.
// Items follow message and block order. MessageIndex is 1-based within this
// tail of MessageCount messages, or zero for as yet unattributed output.
// Tool IDs stay stable across frames. Child output belongs to ParentToolID
// and must not appear as independent rows in the parent run.
type LiveFrame struct {
	Items        []view.Item
	UserEchoes   map[string]string // native echo -> operation ID; empty revokes an ambiguous association
	MessageCount int
	// WindowStart is the first possible message ordinal in a rolling
	// projection (1 initially, 0 for a nonrolling source). Earlier published
	// blocks are scrollback, never native cursors or delivery evidence.
	WindowStart  int
	Title        string // Default title derived from the user message.
	ParentToolID string
	// Request streams omitting the user row can supply the SHA-256 of its
	// projected text for display reconciliation only, never delivery.
	PromptDigest [32]byte
}

// LiveWindowCut widens a minimum row cut to a complete message boundary.
// A result keeps the position of the tool call but has a later ordinal
// than adjacent text. Cross the entire interleaved group before splitting.
func LiveWindowCut(items []view.Item, cut int) (int, int) {
	through, highest := 0, 0
	for i := range items {
		n := items[i].MessageIndex
		highest = max(highest, n)
		if i < cut || n > 0 && n <= through {
			cut, through = max(cut, i+1), highest
		}
	}
	return cut, through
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
	Compacting *bool
	Working    *view.Working
	Model      *view.ModelInfo
	Thinking   *string
	Speed      *string
	Stats      *view.Stats
	Failed     bool
}
