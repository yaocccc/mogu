//go:build linux

package daemon_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/extensions/protocol"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestRouteLiveBackgroundSnapshots(t *testing.T) {
	p := piScenarioFixture(t, "Workers", 1)
	p.hold()
	const receipt = `{"kind":"worker-ui","background":true,"originToolCallId":"parent","batchId":"batch","revision":1,"tasks":[{"index":0,"usage":{"turns":1,"lastInput":4,"output":1}}]}`
	const result = `"content":[{"type":"text","text":"receipt"}],"details":` + receipt
	notice := func(batch string, revision, output, finished int) string {
		body := fmt.Sprintf(`{"name":"tool.snapshot","data":{"toolName":"worker","toolCallId":"parent","details":{"kind":"worker-ui","background":true,"originToolCallId":"parent","batchId":%q,"revision":%d,"finishedAt":%d,"tasks":[{"index":0,"transcript":{"version":1,"id":"`+tDone+`"},"usage":{"turns":1,"lastInput":12,"output":%d}}]}}}`, batch, revision, finished, output)
		raw, err := json.Marshal(map[string]string{"type": "extension_ui_request", "method": "notify", "message": protocol.EventPrefix + body})
		require.NoError(t, err)
		return string(raw)
	}
	check := func(s proto.Snapshot, revision int, input, output float64) {
		t.Helper()
		i, ok := toolItem(s.Items, "worker")
		require.That(t, ok && i.ToolID == "parent" && i.HasResult && !i.Running && !i.Error && i.Text == "receipt", i)
		var v struct{ Revision int }
		require.NoError(t, json.Unmarshal(i.Details, &v))
		require.That(t, v.Revision == revision && s.Meta.Working.Input == input && s.Meta.Working.Output == output, string(i.Details), s.Meta.Working)
	}
	barrier := func(turn int) proto.Snapshot {
		t.Helper()
		p.emit(fmt.Sprintf(`{"type":"turn_start","turnIndex":%d}`, turn-1))
		return p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool {
			return s.Meta.Busy && s.Meta.Working.Active && s.Meta.Working.Turn == turn
		})
	}
	p.emit(
		`{"type":"message_end","message":{"role":"assistant","usage":{"output":0},"stopReason":"toolUse","content":[{"type":"toolCall","id":"parent","name":"worker","arguments":{}}]}}`,
		`{"type":"tool_execution_start","toolCallId":"parent","toolName":"worker","args":{}}`,
		notice("batch", 8, 99, 1),
		`{"type":"tool_execution_end","toolCallId":"parent","toolName":"worker","result":{`+result+`}}`,
		notice("batch", 3, 34, 0),
	)
	live := barrier(2)
	check(live, 3, 12, 34)
	ref := proto.WorkerTranscriptParams{Session: p.h, ToolID: "parent", Task: task(0), BindingEpoch: &live.Meta.BindingEpoch}
	// A random snapshot never grants a read. Here the original successful
	// receipt is registered and only its own newer update is admissible.
	child, e := p.w.transcript(ref)
	require.That(t, e == nil && child.ID == tDone && child.Ended && child.Revision > 0 && transcriptReads(t, p.root, tDone) == 1, e, child)
	ref.Revision = child.Revision
	again, e := p.w.transcript(ref)
	require.That(t, e == nil && again.Unchanged && transcriptReads(t, p.root, tDone) == 1, e, again)
	p.emit(notice("batch", 3, 97, 0), notice("batch", 2, 98, 0), notice("other", 8, 99, 1),
		`{"type":"tool_execution_end","toolCallId":"parent","toolName":"worker","result":{"content":[{"type":"text","text":"duplicate"}]}}`,
		`{"type":"message_end","message":{"role":"toolResult","toolCallId":"parent","toolName":"worker","isError":false,`+result+`}}`)
	check(barrier(3), 3, 12, 34)
	p.emit(`{"type":"message_end","message":{"role":"assistant","usage":{"output":0},"content":[{"type":"text","text":"done"}]}}`, `{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")
	// The user cursor changes only when native history replaces the preview.
	check(p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && len(s.Items) == 3 && s.Items[0].ID != live.Items[0].ID
	}), 3, 12, 34)
	p.emit(notice("batch", 4, 42, 0))
	check(p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy && s.Meta.Working.Output == 42 }), 4, 12, 42)
	op, err := p.submit("again", "next", "/controller-hold")
	require.That(t, err == nil && op.State == "accepted", err, op)
	p.emit(notice("batch", 5, 50, 1), notice("batch", 6, 99, 2))
	check(barrier(1), 5, 0, 0)
}
