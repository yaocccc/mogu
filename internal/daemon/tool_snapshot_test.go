package daemon

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/extensions/protocol"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func snapshotEvent(id, name, details string) rpc.Event {
	body := marshal(map[string]any{"name": "tool.snapshot", "data": map[string]any{"toolCallId": id, "toolName": name, "details": json.RawMessage(details)}})
	return rpc.Event{Data: marshal(map[string]string{"type": "extension_ui_request", "method": "notify", "message": protocol.EventPrefix + string(body)})}
}

func TestWorkerSnapshotRunUsage(t *testing.T) {
	h := newHandle(workerUsageServer(t), "", "")
	h.client = &rpc.Client{}
	const base = `"kind":"worker-ui","background":true,"originToolCallId":"call","batchId":"batch"`
	const receipt = `{` + base + `,"revision":1,"tasks":[{"index":0,"usage":{"turns":1,"lastInput":4,"output":1}}]}`
	const final = `{` + base + `,"revision":2,"finishedAt":5000,"tasks":[{"index":0,"usage":{"turns":1,"lastInput":12,"output":42}}]}`
	start := rpc.Event{Data: []byte(`{"type":"agent_start"}`)}
	h.apply([]rpc.Event{
		start,
		{Data: []byte(`{"type":"tool_execution_end","toolName":"worker","toolCallId":"call","result":{"details":` + receipt + `}}`)},
		{Data: []byte(`{"type":"agent_settled"}`)},
		start,
	})
	h.apply([]rpc.Event{snapshotEvent("call", "worker", final)})
	s := h.captureSnapshot()
	require.That(t, len(s.Items) == 1 && string(s.Items[0].Details) == final, s.Items)
	w := s.Meta.Working
	require.That(t, w.Active && w.Input == 0 && w.Output == 0, w)

	// The old receipt still supplies the native message ordinal and text,
	// but neither its usage nor its older details belong to this run.
	const replay = `{"type":"message_end","message":{"role":"toolResult","toolName":"worker","toolCallId":"call","content":[{"type":"text","text":"receipt"}],"details":` + receipt + `}}`
	h.apply([]rpc.Event{{Data: []byte(replay)}})
	s = h.captureSnapshot()
	require.That(t, len(s.Items) == 1 && s.Items[0].MessageIndex == 1 && s.Items[0].Text == "receipt" && string(s.Items[0].Details) == final, s.Items)
	w = s.Meta.Working
	require.That(t, w.Active && w.Input == 0 && w.Output == 0, w)

	// Only the retained occurrence is fenced, not adjacent work in this run.
	const current = `{"type":"message_end","message":{"role":"toolResult","toolName":"worker","toolCallId":"new","details":{"kind":"worker-ui","batchId":"new","tasks":[{"index":0,"usage":{"turns":1,"lastInput":8,"output":3}}]}}}`
	h.apply([]rpc.Event{{Data: []byte(current)}, {Data: []byte(replay)}, {Data: []byte(`{"type":"turn_start","turnIndex":1}`)}})
	w = h.captureSnapshot().Meta.Working
	require.That(t, w.Active && w.Turn == 2 && w.Input == 8 && w.Output == 3, w)
}

func TestWorkerBackgroundToolSnapshots(t *testing.T) {
	h := newHandle(workerUsageServer(t), "", "")
	h.client = &rpc.Client{}
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 16)}
	h.subs[p] = &transcriptWindow{toolDisplay: true, budget: defaultHistoryBytes, lazyToolDetails: true}
	const receipt = `{"kind":"worker-ui","background":true,"originToolCallId":"call","batchId":"fixture-batch","revision":1,"tasks":[]}`
	const result = `{"role":"toolResult","toolName":"worker","toolCallId":"call","content":[{"type":"text","text":"receipt"}],"details":` + receipt + `}`
	const history = `{"leafId":"r","entries":[{"type":"message","id":"r","parentId":null,"message":` + result + `}]}`
	live := strings.Replace(workerExampleLive, `{`, `{"background":true,"originToolCallId":"call","revision":2,`, 1)
	notice := snapshotEvent("call", "worker", live)
	h.apply([]rpc.Event{notice})
	require.That(t, len(h.snapshot.Items) == 0 && h.working.View().Output == 0, "an unsolicited update created a tool or usage")
	h.apply([]rpc.Event{
		{Data: []byte(`{"type":"agent_start"}`)},
		{Data: []byte(`{"type":"tool_execution_end","toolName":"worker","toolCallId":"call","result":` + result + `}`)},
		{Data: []byte(`{"type":"message_end","message":` + result + `}`)},
		{Data: []byte(`{"type":"agent_settled"}`)},
	})
	before := h.captureSnapshot()
	require.That(t, len(before.Items) == 1 && before.Items[0].Text == "receipt", before)
	prepared, err := h.state.SnapshotPreparation().Prepare(nil, []byte(history), nil)
	require.NoError(t, err)
	for len(p.out) != 0 {
		receiveWindowPatch(t, p)
	}
	h.apply([]rpc.Event{notice})
	require.That(t, len(p.out) == 1, "expected one patch and no raw notice")
	patch := receiveWindowPatch(t, p)
	require.That(t, patch.Items != nil && len(patch.Items.Items) == 1 && patch.Items.Items[0].Display != nil, "missing lazy card patch")
	row := patch.Items.Items[0].Display.Blocks[0].Rows[0]
	require.That(t, workerExampleText(row.Hint) == "edit cards.go" && workerExampleText(row.Meta) == "normal · 2 turns · ↑2K ↓1K", row)
	require.That(t, !h.working.Active && !h.state.Busy && h.snapshot.Revision > before.Revision, h.snapshot)
	require.That(t, string(before.Items[0].Details) == receipt, "mutated retained snapshot")
	usage := h.working.View()
	require.That(t, usage.Input == 2400 && usage.Output == 650, usage)
	check := childAccessCheck(t, h, proto.WorkerTranscriptParams{ToolID: "call", Task: new(7)})
	check(true)
	project := func() proto.Snapshot {
		snap := h.captureSnapshot()
		h.subscribeWindow(&snap, proto.SessionRef{MaxBytes: defaultHistoryBytes, ToolDisplay: true})
		return snap
	}
	card := func() {
		t.Helper()
		items := project().Items
		require.That(t, len(items) == 1 && !items[0].Running && items[0].Text == "receipt" && items[0].Display != nil, "wrong tool state")
		row := items[0].Display.Blocks[0].Rows[0]
		workerExampleMarker(t, row, "[loading]", "accent", "running")
		require.That(t, workerExampleText(row.Hint) == "edit cards.go", row)
	}
	card()
	delete(h.subs, p)
	h.state.ApplySnapshot(prepared)
	h.publish()
	reconnected := h.captureSnapshot()
	h.subs[p] = h.subscribeWindow(&reconnected, proto.SessionRef{MaxBytes: defaultHistoryBytes, ToolDisplay: true})
	workerExampleContains(t, reconnected.Items[0].Display, "cards.go")
	card()
	check(true)
	unchanged := h.snapshot.Revision
	h.apply([]rpc.Event{notice, snapshotEvent("other", "worker", live), snapshotEvent("call", "other", live),
		{Data: []byte(`{"type":"tool_execution_update","toolName":"worker","toolCallId":"call","partialResult":{"details":{}}}`)},
		snapshotEvent("call", "worker", strings.ReplaceAll(strings.Replace(live, `"revision":2`, `"revision":4`, 1), "fixture-batch", "wrong")),
		snapshotEvent("call", "worker", receipt)})
	require.That(t, h.snapshot.Revision == unchanged, "duplicate or unrelated update published")
	check(true)
	h.apply([]rpc.Event{{Data: []byte(`{"type":"agent_start"}`)}, {Data: []byte(`{"type":"message_end","message":` + result + `}`)}})
	card()
	final := strings.NewReplacer(`"revision":2`, `"revision":3,"finishedAt":5000`, `"running"`, `"completed"`, `"queued"`, `"completed"`, `"output":650`, `"output":1100`).Replace(live)
	final = strings.Replace(final, `"index":7`, `"index":7,"finishedAt":5000,"result":{"status":"completed","summary":["Cards ported"]}`, 1)
	// A UUID read can be in flight when collection beats the last snapshot.
	byID := proto.WorkerTranscriptParams{ID: childID}
	original, errRead := h.subsessionTask(byID)
	require.That(t, errRead == nil && original.Active && original.toolID == "call", errRead, original)
	binding := original.binding(h.routes.epoch)
	collected := strings.Replace(final, `{`, `{"continuation":true,"payload":{"status":"completed","result":"private report"},`, 1)
	message := `{"role":"toolResult","toolName":"worker","toolCallId":"collect","content":[{"type":"text","text":"private output"}],"details":` + collected + `}`
	h.apply([]rpc.Event{
		{Data: []byte(`{"type":"tool_execution_end","toolName":"worker","toolCallId":"collect","result":` + message + `}`)},
		{Data: []byte(`{"type":"message_end","message":` + message + `}`)},
	})
	m, e := h.subsessionTask(byID)
	require.That(t, e == nil && m.Active && m.binding(h.routes.epoch) == binding, "collection replaced the live recording", e, m)
	_, denied := h.subsessionTask(proto.WorkerTranscriptParams{ToolID: "collect", Task: new(7)})
	require.That(t, denied != nil && denied.Code == proto.CodeNotFound, denied)
	items := project().Items
	require.That(t, len(items) == 2 && items[1].ToolID == "collect" && items[1].Display != nil, items)
	ack := items[1].Display
	require.That(t, workerExampleText(ack.Title) == "Collected 2 implement", ack.Title)
	require.That(t, ack.Timer != nil && ack.Timer.StartedAt == 1000 && ack.Timer.FinishedAt == 5000, ack.Timer)
	require.That(t, len(ack.Blocks) == 1 && len(ack.Blocks[0].Rows) == 2, ack)
	row = ack.Blocks[0].Rows[0]
	require.That(t, workerExampleText(row.Spans) == "Port worker cards" && row.Timer != nil && row.Timer.FinishedAt == 5000, row)
	workerExampleMarker(t, row, "✓", "success", "completed")
	scope := toolview.Scope{Session: h.id}
	task, recording := workerExampleTaskFor(t, h.display.registry, h.snapshot.Items[1], row, scope)
	require.That(t, recording == nil, recording)
	workerExampleContains(t, task, "Cards ported")
	visible := string(marshal([]any{ack, task}))
	require.That(t, !strings.Contains(visible, "fixture-batch") && !strings.Contains(visible, "private"), visible)
	require.That(t, h.working.View().Output == 1100, h.working.View())
	h.apply([]rpc.Event{snapshotEvent("call", "worker", final)})
	m, e = h.subsessionTask(byID)
	require.That(t, e == nil && !m.Active && m.binding(h.routes.epoch) == binding, e, m)
	require.That(t, h.working.View().Output == 1100 && h.state.Busy, h.working.View())
	finished := h.snapshot.Revision
	h.apply([]rpc.Event{notice, snapshotEvent("call", "worker", strings.Replace(live, `"revision":2`, `"revision":7`, 1))})
	require.That(t, h.snapshot.Revision == finished && !h.snapshot.Items[0].Running, "late snapshot revived a finished task")
	main := project().Items[0].Display
	require.That(t, workerExampleText(main.Title) == "2 implement", main.Title)
	workerExampleContains(t, main, "completed")
	task, recording = workerExampleTaskFor(t, h.display.registry, h.snapshot.Items[0], main.Blocks[0].Rows[0], scope)
	require.That(t, recording != nil, task)
	workerExampleContains(t, task, "Cards ported")
	h.resetLive()
	h.client = &rpc.Client{}
	h.state.ApplySnapshot(prepared)
	h.publish()
	h.apply([]rpc.Event{notice})
	require.That(t, string(h.snapshot.Items[0].Details) == receipt, "receipt from history authorized a stale update")
	check(false)
}
