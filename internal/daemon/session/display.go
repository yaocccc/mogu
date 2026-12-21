// Package session holds display state, history projection contracts and
// filesystem identity for the daemon. Native replay belongs to each backend.
package session

import (
	"math"
	"strings"

	"github.com/yaocccc/mogu/internal/view"
)

type ModelInfo = view.ModelInfo
type Stats = view.Stats
type Image = view.Image
type Item = view.Item

// State is the actor's display projection, never a native history or replay cache.
type State struct {
	ID, File, Name, Cwd, Thinking string
	Model                         ModelInfo
	Stats                         Stats
	Items                         []Item
	MessageCount                  int
	Busy, Compacting              bool
	Steering, FollowUp            []string
}

// WorkingState holds display counters for a locally assembled stream.
// A writer-projected Working view takes precedence when present.
type WorkingState view.Working

func (w *WorkingState) Reset() { *w = WorkingState{} }

func (w WorkingState) View() view.Working {
	if math.IsNaN(w.Input) || math.IsInf(w.Input, 0) || w.Input < 0 {
		w.Input = 0
	}
	if math.IsNaN(w.Output) || math.IsInf(w.Output, 0) || w.Output < 0 {
		w.Output = 0
	}
	return view.Working(w)
}

// ItemChange describes a proven unchanged prefix or an append-only delta.
// An in-place replacement also saves the previous item for the actor's diff.
type ItemChange struct {
	Unchanged      []Item
	Previous       *Item
	Text, Thinking string
}

// DisplayName is presentation-only; it never renames the saved session.
func DisplayName(state State) string {
	if strings.TrimSpace(state.Name) != "" {
		return state.Name
	}
	for _, item := range state.Items {
		if item.Role == "user" && strings.TrimSpace(item.Text) != "" {
			return item.Text
		}
	}
	return ""
}
