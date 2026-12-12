package daemon_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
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

// The fake Pi's /mogu-worker batch reaches subscribers over the real
// WebSocket: first a running worker item whose kind=worker-ui details arrive
// unchanged, then the finished item carrying the final snapshot.
func TestFixtureWorkerBatch(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	s := a.snapshot(i.Session)
	a.events = nil
	id := a.send(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "/mogu-worker"})

	// The fixture runs the batch in the background like a real Pi, so the
	// prompt is acknowledged first; follow patches until the item finishes.
	var running *workerDetails
	applied, finished := 0, false
	for !finished {
		a.read()
		for ; applied < len(a.events); applied++ {
			ev := a.events[applied]
			if ev.Event != proto.EventSessionPatch {
				continue
			}
			var p proto.Patch
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				t.Fatal(err)
			}
			if err := s.Apply(p); err != nil {
				t.Fatal(err)
			}
			if it, ok := toolItem(s.Items, "worker"); ok && it.Running && running == nil && len(it.Details) > 0 {
				var d workerDetails
				if err := json.Unmarshal(it.Details, &d); err != nil {
					t.Fatalf("running details: %v %s", err, it.Details)
				}
				running = &d
			}
			if it, ok := toolItem(s.Items, "worker"); ok && !it.Running && it.HasResult {
				finished = true
			}
		}
	}
	if e := a.wait(id, nil); e != nil {
		t.Fatal(e)
	}
	if running == nil {
		t.Fatal("no running worker item with details reached the subscriber")
	}
	if running.Kind != "worker-ui" || running.BatchID != "fixture-batch" || running.Status != "running" || len(running.Tasks) != 2 ||
		running.Tasks[0].Status != "running" || running.Tasks[1].Status != "queued" || running.Tasks[0].Usage["lastInput"] == 0 {
		t.Fatalf("running details: %+v", running)
	}

	final := a.snapshot(i.Session)
	it, ok := toolItem(final.Items, "worker")
	if !ok || it.Running || !it.HasResult || !strings.Contains(it.Text, "WORKER_BATCH_DONE") {
		t.Fatalf("finished worker item: %+v", it)
	}
	var d workerDetails
	if err := json.Unmarshal(it.Details, &d); err != nil {
		t.Fatal(err)
	}
	if d.Kind != "worker-ui" || d.Status != "completed" || len(d.Tasks) != 2 || d.Tasks[0].Status != "completed" ||
		d.Tasks[1].Result == nil || d.Tasks[1].Result.Summary[0] != "WORKER_TASK_TWO_DONE" {
		t.Fatalf("final details: %+v", d)
	}
}

// /mogu-big yields a bash item with every one of its 300 lines.
func TestFixtureBigToolResult(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	s := a.snapshot(i.Session)
	oldCalls := make(map[string]bool)
	for _, it := range s.Items {
		oldCalls[it.ToolID] = true
	}
	a.events = nil
	a.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "/mogu-big"}, nil)
	// wait may already have buffered patches while waiting for the prompt ACK.
	var result view.Item
	for next := 0; !result.HasResult; {
		if next == len(a.events) {
			a.read()
			continue
		}
		ev := a.events[next]
		next++
		if ev.Event != proto.EventSessionPatch {
			continue
		}
		var p proto.Patch
		if err := json.Unmarshal(ev.Data, &p); err != nil {
			t.Fatal(err)
		}
		if err := s.Apply(p); err != nil {
			t.Fatal(err)
		}
		if it, ok := toolItem(s.Items, "bash"); ok && it.ToolID != "" && !oldCalls[it.ToolID] && !it.Running && it.HasResult {
			result = it
		}
	}
	lines := strings.Split(result.Text, "\n")
	if len(lines) != 300 || result.Error {
		t.Fatalf("bash result: lines=%d error=%t", len(lines), result.Error)
	}
	for i, line := range lines {
		if line != fmt.Sprintf("BIG_LINE_%d", i+1) {
			t.Fatalf("unexpected line %d: %q", i+1, line)
		}
	}
	it, ok := toolItem(a.snapshot(i.Session).Items, "bash")
	if !ok || it.ToolID != result.ToolID || it.Running || it.Error || !it.HasResult || it.Text != result.Text {
		t.Fatalf("resubscribed bash result differs for %s", result.ToolID)
	}
}
