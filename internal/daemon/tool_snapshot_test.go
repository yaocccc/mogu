package daemon

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// The driver publishes cumulative usage for a particular run. Use the
// registered worker observer for those counters, not the actor's local state.
func workerUsageLine(h *handle, run int64, id, details string) *view.Working {
	u := newToolUsage(h.childViews())
	u.ApplyToolDetails("worker", id, json.RawMessage(details))
	w := session.WorkingState{Started: time.Unix(run, 0), Active: true, Present: true, Turn: 1, Extensions: u}
	return new(w.View())
}

func workerToolEnd(h *handle, item view.Item, receipt *driver.ToolSnapshot, usage *view.Working) {
	w := h.routes.writer
	h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.ToolUpdated, ItemID: item.ToolID, TurnID: "display",
		Live:    &driver.LiveFrame{Items: []view.Item{item}, MessageCount: item.MessageIndex},
		Display: &driver.DisplayUpdate{ToolName: item.ToolName, Finished: true, Details: item.Details},
		Report:  &driver.ToolReport{ToolID: item.ToolID, ToolName: item.ToolName, End: true, Details: item.Details},
		State:   &driver.StateUpdate{Snapshot: receipt, Working: usage}})
}

func snapshotEvent(h *handle, snapshot driver.ToolSnapshot, usage *view.Working) {
	w := h.routes.writer
	h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.StateUpdated,
		State: &driver.StateUpdate{Snapshot: &snapshot, Working: usage}})
}

func TestWorkerSnapshotRunUsage(t *testing.T) {
	h := projectionHandle(t, workerUsageServer(t))
	w := h.routes.writer
	const base = `"kind":"worker-ui","background":true,"originToolCallId":"call","batchId":"batch"`
	const receipt = `{` + base + `,"revision":1,"tasks":[{"index":0,"usage":{"turns":1,"lastInput":4,"output":1}}]}`
	const final = `{` + base + `,"revision":2,"finishedAt":5000,"tasks":[{"index":0,"usage":{"turns":1,"lastInput":12,"output":42}}]}`
	h.routes.unkeyedStarted = true
	tailAccept(h)
	card := view.Item{ID: "tool:call", Role: "tool", ToolName: "worker", ToolID: "call", HasResult: true, Details: json.RawMessage(receipt)}
	sub := driver.ToolSnapshot{ToolID: "call", ToolName: "worker", BatchID: "batch", Revision: 1, Details: card.Details}
	workerToolEnd(h, card, &sub, workerUsageLine(h, 1, "call", receipt))
	require.That(t, h.snapshot.Meta.Working.Input == 4 && h.snapshot.Meta.Working.Output == 1)
	tailEnd(h, "result", driver.TurnCompleted)
	delete(h.routes.turns, "")
	h.routes.unkeyedStarted = true
	tailAccept(h)
	h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.TurnStarted,
		State: &driver.StateUpdate{Working: &view.Working{Active: true, Present: true, Started: time.Unix(2, 0), Turn: 1}}})
	done := sub
	done.Revision, done.FinishedAt, done.Details = 2, 5000, json.RawMessage(final)
	snapshotEvent(h, done, workerUsageLine(h, 1, "call", final))
	s := h.captureSnapshot()
	require.That(t, len(s.Items) == 1 && string(s.Items[0].Details) == final, s.Items)
	usage := s.Meta.Working
	require.That(t, usage.Active && usage.Input == 0 && usage.Output == 0, usage)

	// The late native receipt supplies its ordinal and text, but cannot
	// undo the snapshot or contribute usage to the new run.
	card.MessageIndex, card.Text = 1, "receipt"
	tailRead(h, "result", card)
	s = h.captureSnapshot()
	require.That(t, len(s.Items) == 1 && s.Items[0].MessageIndex == 1 && s.Items[0].Text == "receipt" && string(s.Items[0].Details) == final, s.Items)
	usage = s.Meta.Working
	require.That(t, usage.Active && usage.Input == 0 && usage.Output == 0, usage)

	// A cumulative replay of the old call must not hide adjacent work.
	const current = `{"kind":"worker-ui","batchId":"new","tasks":[{"index":0,"usage":{"turns":1,"lastInput":8,"output":3}}]}`
	line := workerUsageLine(h, 2, "new", current)
	line.Turn = 2
	item := view.Item{ID: "tool:new", Role: "tool", ToolName: "worker", ToolID: "new", HasResult: true, Details: json.RawMessage(current), MessageIndex: 1}
	card.MessageIndex = 2
	h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.ToolUpdated, ItemID: "call", TurnID: "next",
		Live: &driver.LiveFrame{Items: []view.Item{item, card}, MessageCount: 2}, State: &driver.StateUpdate{Working: line}})
	s = h.captureSnapshot()
	require.That(t, len(s.Items) == 2 && s.Items[1].ToolID == "new" && string(s.Items[0].Details) == final, s.Items)
	usage = s.Meta.Working
	require.That(t, usage.Active && usage.Turn == 2 && usage.Input == 8 && usage.Output == 3, usage)
}

func TestWorkerBackgroundToolSnapshots(t *testing.T) {
	h := projectionHandle(t, workerUsageServer(t))
	w := h.routes.writer
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 16)}
	h.subscribeTestPeer(p, proto.SessionRef{ToolDisplay: true, LazyToolDetails: true})
	const receipt = `{"kind":"worker-ui","background":true,"originToolCallId":"call","batchId":"fixture-batch","revision":1,"tasks":[]}`
	const result = `{"role":"toolResult","toolName":"worker","toolCallId":"call","content":[{"type":"text","text":"receipt"}],"details":` + receipt + `}`
	const history = `{"type":"message","id":"r","parentId":null,"message":` + result + `}`
	live := strings.Replace(workerExampleLive, `{`, `{"background":true,"originToolCallId":"call","revision":2,`, 1)
	sub := driver.ToolSnapshot{ToolID: "call", ToolName: "worker", BatchID: "fixture-batch", Revision: 1, Details: json.RawMessage(receipt)}
	notice := sub
	notice.Revision, notice.Details = 2, json.RawMessage(live)
	progress := workerUsageLine(h, 1, "call", live)
	snapshotEvent(h, notice, progress)
	require.That(t, len(h.snapshot.Items) == 0 && h.snapshot.Meta.Working.Output == 0, "an unsolicited update created a tool or usage")
	h.routes.unkeyedStarted = true
	tailAccept(h)
	item := view.Item{ID: "tool:call", Role: "tool", ToolName: "worker", ToolID: "call", HasResult: true, Text: "receipt", Details: sub.Details}
	line := workerUsageLine(h, 1, "call", receipt)
	workerToolEnd(h, item, &sub, line)
	item.MessageIndex = 1
	h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.ToolUpdated, ItemID: item.ToolID, TurnID: "display",
		Live: &driver.LiveFrame{Items: []view.Item{item}, MessageCount: 1}})
	settled := *line
	settled.Active = false
	h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.TurnEnded, State: &driver.StateUpdate{Working: &settled}})
	tailEnd(h, "r", driver.TurnCompleted)
	delete(h.routes.turns, "")
	h.publish()
	before := h.captureSnapshot()
	require.That(t, len(before.Items) == 1 && before.Items[0].Text == "receipt" && !before.Meta.Busy, before)
	rows, err := session.TimelinePreparation().PrepareSpans(t.Context(), session.Header{Type: "session", ID: h.state.ID}, "",
		strings.NewReader(history), []driver.Span{{Through: "r"}}, session.SpanOptions{Rich: true})
	require.NoError(t, err)
	require.That(t, len(rows) == 1 && rows[0].Err == nil && len(rows[0].Items) == 1 && string(rows[0].Items[0].Details) == receipt)
	for len(p.out) != 0 {
		receiveWindowPatch(t, p)
	}
	snapshotEvent(h, notice, progress)
	require.That(t, len(p.out) == 1, "expected one patch and no raw notice")
	patch := receiveWindowPatch(t, p)
	require.That(t, patch.Items != nil && len(patch.Items.Items) == 1 && patch.Items.Items[0].Display != nil, "missing lazy card patch")
	require.That(t, patch.Items.Items[0].ToolSummary && len(patch.Items.Items[0].Details) == 0, "lazy patch leaked native details")
	row := patch.Items.Items[0].Display.Blocks[0].Rows[0]
	require.That(t, workerExampleText(row.Hint) == "edit cards.go" && workerExampleText(row.Meta) == "normal · 2 turns · ↑2K ↓1K", row)
	require.That(t, !h.snapshot.Meta.Working.Active && !h.snapshot.Meta.Busy && h.snapshot.Revision > before.Revision, h.snapshot)
	require.That(t, string(before.Items[0].Details) == receipt, "mutated retained snapshot")
	usage := h.snapshot.Meta.Working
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
	h.applyRouteHistory(rows[0], true)
	require.That(t, h.routes.tail == "r" && h.routes.stableN == 1 && string(h.snapshot.Items[0].Details) == live)
	reconnected := h.captureSnapshot()
	h.subs[p] = h.subscribeWindow(&reconnected, proto.SessionRef{MaxBytes: defaultHistoryBytes, ToolDisplay: true})
	workerExampleContains(t, reconnected.Items[0].Display, "cards.go")
	card()
	check(true)
	unchanged := h.snapshot.Revision
	wrongID, wrongName, wrongBatch := notice, notice, notice
	wrongID.ToolID, wrongID.Revision = "other", 4
	wrongName.ToolName, wrongName.Revision = "other", 4
	wrongBatch.BatchID, wrongBatch.Revision = "wrong", 4
	wrongBatch.Details = json.RawMessage(strings.ReplaceAll(strings.Replace(live, `"revision":2`, `"revision":4`, 1), "fixture-batch", "wrong"))
	for _, invalid := range []driver.ToolSnapshot{notice, wrongID, wrongName, wrongBatch, sub} {
		snapshotEvent(h, invalid, nil)
		tracked := h.toolUpdates["call"]
		require.That(t, h.snapshot.Revision == unchanged && tracked != nil && tracked.version.Revision == 2, "duplicate or unrelated update advanced the card")
	}
	check(true)
	h.routes.unkeyedStarted = true
	tailAccept(h)
	h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.TurnStarted,
		State: &driver.StateUpdate{Working: &view.Working{Active: true, Present: true, Started: time.Unix(2, 0), Turn: 1}}})
	// A late partial and a replay of the native receipt are both covered.
	partial := item
	partial.Running, partial.Details = true, json.RawMessage(`{}`)
	for _, replay := range []view.Item{partial, item} {
		h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.ToolUpdated, ItemID: replay.ToolID, TurnID: "display",
			Live: &driver.LiveFrame{Items: []view.Item{replay}, MessageCount: 1}})
		card()
		check(true)
	}
	final := strings.NewReplacer(`"revision":2`, `"revision":3,"finishedAt":5000`, `"running"`, `"completed"`, `"queued"`, `"completed"`, `"output":650`, `"output":1100`).Replace(live)
	final = strings.Replace(final, `"index":7`, `"index":7,"finishedAt":5000,"result":{"status":"completed","summary":["Cards ported"]}`, 1)
	// A UUID read can be in flight when collection beats the last snapshot.
	byID := proto.WorkerTranscriptParams{ID: childID}
	original, errRead := h.subsessionTask(byID)
	require.That(t, errRead == nil && original.Active && original.toolID == "call", errRead, original)
	binding := original.binding(h.routes.epoch)
	collected := strings.Replace(final, `{`, `{"continuation":true,"payload":{"status":"completed","result":"private report"},`, 1)
	collection := view.Item{ID: "tool:collect", Role: "tool", ToolName: "worker", ToolID: "collect", HasResult: true,
		Text: "private output", Details: json.RawMessage(collected), MessageIndex: 2}
	workerToolEnd(h, collection, nil, workerUsageLine(h, 2, "collect", collected))
	h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.ToolUpdated, ItemID: "collect", TurnID: "display",
		Live: &driver.LiveFrame{Items: []view.Item{item, collection}, MessageCount: 2}})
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
	require.That(t, h.snapshot.Meta.Working.Output == 1100, h.snapshot.Meta.Working)
	done := notice
	done.Revision, done.FinishedAt, done.Details = 3, 5000, json.RawMessage(final)
	snapshotEvent(h, done, nil)
	m, e = h.subsessionTask(byID)
	require.That(t, e == nil && !m.Active && m.binding(h.routes.epoch) == binding, e, m)
	require.That(t, h.snapshot.Meta.Working.Output == 1100 && h.snapshot.Meta.Busy, h.snapshot.Meta.Working)
	finished := h.snapshot.Revision
	late := notice
	late.Revision, late.Details = 7, json.RawMessage(strings.Replace(live, `"revision":2`, `"revision":7`, 1))
	snapshotEvent(h, notice, nil)
	snapshotEvent(h, late, nil)
	require.That(t, h.snapshot.Revision == finished && !h.snapshot.Items[0].Running, "late snapshot revived a finished task")
	main := project().Items[0].Display
	require.That(t, workerExampleText(main.Title) == "2 implement", main.Title)
	workerExampleContains(t, main, "completed")
	task, recording = workerExampleTaskFor(t, h.display.registry, h.snapshot.Items[0], main.Blocks[0].Rows[0], scope)
	require.That(t, recording != nil, task)
	workerExampleContains(t, task, "Cards ported")
	tailEnd(h, "", driver.TurnCompleted)
	delete(h.routes.turns, "")
	h.stopLiveDisplay(true)
	require.NoError(t, w.Close())
	key := w.Source().Key
	next, err := h.routes.controller.Open(t.Context(), h.s.backends, h.source, driver.OpenRequest{
		Epoch: h.routes.epoch + 1, CWD: h.state.Cwd, Resume: &key,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		close(h.done)
		_ = next.Close()
		h.ops.Wait()
	})
	h.routes.writer, h.routes.epoch = next, next.Source().Epoch
	h.watchRoute(next)
	h.installRouteHistory(rows[0])
	h.publish()
	snapshotEvent(h, notice, nil)
	require.That(t, len(h.toolUpdates) == 0 && len(h.snapshot.Items) == 1 && string(h.snapshot.Items[0].Details) == receipt,
		"receipt from history authorized a stale update")
	check(false)
	// Even if history contains the recording itself, it cannot restore the live grant.
	item.Details = notice.Details
	h.installRouteHistory(session.ProjectedSpan{Items: []view.Item{item}, MessageCount: 1})
	h.publish()
	check(false)
}
