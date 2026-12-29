// Package session holds display state, history projection contracts and
// filesystem identity for the daemon. Native replay belongs to each backend.
package session

import (
	"cmp"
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
	ID, Cwd, Thinking     string
	IndexName, NativeName string
	Model                 ModelInfo
	Stats                 Stats
	Items                 []Item
	MessageCount          int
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

// Title is shared by live views and history rows. Only message fallbacks
// have a display length limit.
func Title(indexName, nativeName, first string) string {
	if name := cmp.Or(indexName, nativeName); name != "" {
		return name
	}
	return view.MessageTitle(first)
}

// DisplayName is presentation-only; it never renames the saved session.
func DisplayName(state State) string {
	if name := cmp.Or(state.IndexName, state.NativeName); name != "" {
		return name
	}
	for i := range state.Items {
		item := &state.Items[i]
		if item.Role == "user" && strings.TrimSpace(item.Text) != "" {
			return item.Text
		}
	}
	return ""
}
