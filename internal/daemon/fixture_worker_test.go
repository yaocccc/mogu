package daemon_test

import (
	"encoding/json"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// toolItem returns the latest item of tool name (the fake history has older ones).
func toolItem(items []view.Item, name string) (view.Item, bool) {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].ToolName == name {
			return items[i], true
		}
	}
	return view.Item{}, false
}

// Read buffered patches first: wait may already have received some before the prompt ACK.
func (w *wire) fixtureToolUpdates(s proto.Snapshot, name string) iter.Seq[view.Item] {
	return func(yield func(view.Item) bool) {
		for next := 0; ; next++ {
			for next == len(w.events) {
				w.read()
			}
			ev := w.events[next]
			if ev.Event != proto.EventSessionPatch {
				continue
			}
			var p proto.Patch
			require.NoError(w.t, json.Unmarshal(ev.Data, &p))
			require.NoError(w.t, s.Apply(p))
			if it, ok := toolItem(s.Items, name); ok && !yield(it) {
				return
			}
		}
	}
}

// Gate only the terminal event. RPC and native tool updates stay live.
func holdWorkerResult(t *testing.T, f fixture) func() {
	t.Helper()
	gate := filepath.Join(f.root, "hold-worker-result")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	t.Cleanup(func() { os.Remove(gate) })
	return func() { require.NoError(t, os.Remove(gate)) }
}

// /mogu-big yields a bash item with every one of its 300 lines.
func TestFixtureBigToolResult(t *testing.T) {
	a := setup(t, 0).connect(t)
	i := a.create()
	s := a.snapshot(i.Session)
	oldCalls := make(map[string]bool)
	for _, it := range s.Items {
		oldCalls[it.ToolID] = true
	}
	a.events = nil
	a.turn(i, "/mogu-big")
	var result view.Item
	for it := range a.fixtureToolUpdates(s, "bash") {
		if it.ToolID != "" && !oldCalls[it.ToolID] && !it.Running && it.HasResult {
			result = it
			break
		}
	}
	lines := strings.Split(result.Text, "\n")
	require.Thatf(t, len(lines) == 300 && !result.Error, "bash result: lines=%d error=%t", len(lines), result.Error)
	for i, line := range lines {
		require.Thatf(t, line == fmt.Sprintf("BIG_LINE_%d", i+1), "unexpected line %d: %q", i+1, line)
	}
	it, ok := toolItem(a.snapshot(i.Session).Items, "bash")
	require.Thatf(t, ok && it.ToolID == result.ToolID && !it.Running && !it.Error && it.HasResult && it.Text == result.Text, "resubscribed bash result differs for %s", result.ToolID)
}
