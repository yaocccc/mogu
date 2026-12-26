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

// workerDetails is the part of a kind=worker-ui payload the cards read.
type workerDetails struct {
	Kind    string `json:"kind"`
	BatchID string `json:"batchId"`
	Status  string `json:"status"`
	Tasks   []struct {
		Status string         `json:"status"`
		Title  string         `json:"title"`
		Usage  map[string]int `json:"usage"`
		Result *struct {
			Summary []string `json:"summary"`
		} `json:"result"`
	} `json:"tasks"`
}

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

// The fake Pi's /mogu-worker batch reaches subscribers over the real
// WebSocket: first a running worker item whose kind=worker-ui details arrive
// unchanged, then the finished item carrying the final snapshot.
func TestFixtureWorkerBatch(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	release := holdWorkerResult(t, f)
	i := a.create()
	s := a.snapshot(i.Session)
	a.events = nil
	q := a.submitParams(i, "/mogu-worker")
	id := a.send(proto.MethodSessionSubmit, q)

	// The fixture runs the batch in the background like a real Pi, so the
	// prompt is acknowledged first; follow patches until the item finishes.
	var running *workerDetails
	for it := range a.fixtureToolUpdates(s, "worker") {
		if it.Running && running == nil && len(it.Details) > 0 {
			running = new(workerDetails)
			err := json.Unmarshal(it.Details, running)
			require.Thatf(t, err == nil, "running details: %v %s", err, it.Details)
			release()
		}
		if !it.Running && it.HasResult {
			break
		}
	}
	var op proto.OperationStatus
	a.mustWait(id, &op)
	require.That(t, op.OperationID == q.OperationID && op.State == "accepted", op)
	require.That(t, running != nil, "no running worker item with details reached the subscriber")
	require.Thatf(t, running.Kind == "worker-ui" && running.BatchID == "fixture-batch" && running.Status == "running" && len(running.Tasks) == 2 && running.Tasks[0].Status == "running" && running.Tasks[1].Status == "queued" && running.Tasks[0].Usage["lastInput"] != 0, "running details: %+v", running)

	final := a.snapshot(i.Session)
	it, ok := toolItem(final.Items, "worker")
	require.Thatf(t, ok && !it.Running && it.HasResult && strings.Contains(it.Text, "WORKER_BATCH_DONE"), "finished worker item: %+v", it)
	var d workerDetails
	require.NoError(t, json.Unmarshal(it.Details, &d))
	require.Thatf(t, d.Kind == "worker-ui" && d.Status == "completed" && len(d.Tasks) == 2 && d.Tasks[0].Status == "completed" && d.Tasks[1].Result != nil && d.Tasks[1].Result.Summary[0] == "WORKER_TASK_TWO_DONE", "final details: %+v", d)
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
