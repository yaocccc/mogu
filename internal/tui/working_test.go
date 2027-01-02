package tui

import (
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestWorkingCallEvidence(t *testing.T) {
	start := time.Unix(100, 0)
	for turn, prefix := range []string{"", "1 turn · ", "2 turns · "} {
		w := view.Working{Started: start, Turn: turn}
		require.That(t, workingText(w, start.Add(time.Second), true) == prefix+"1s", turn)
		w.Input, w.Output = 8, 12
		got := workingText(w, start.Add(3*time.Second), true)
		require.That(t, got == prefix+"↑8 ↓12 · 4.0 TPS · 3s", got)
	}
}
