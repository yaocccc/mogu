package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestWorkerRecordingBinding(t *testing.T) {
	s := workerUsageServer(t)
	// Recording grants are independent of the example's cards and usage.
	const audit = `return {id="audit",description="Test",onLoad=function(m)
		m.tools.transcript{driver={"pi"},tool="worker",rpc="audit.transcript",
			when={path="details.continuation",ne=true},each="details.tasks",
			index=".index",ref=".transcript",active={path=".status",eq="running"},collapseTools=true}
	end}`
	require.NoError(t, os.WriteFile(filepath.Join(s.cfg.StateDir, "plugins", "audit.lua"), []byte(audit), 0600))
	require.NoError(t, s.plugins.manager.Reload([]string{"worker", "audit"}))
	h := projectionHandle(t, s)
	w := h.routes.writer
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 16)}
	h.subscribeTestPeer(p, proto.SessionRef{ToolDisplay: true, LazyToolDetails: true})

	// Only the original live result may grant access to the recording.
	h.routes.unkeyedStarted = true
	tailAccept(h)
	result := func(items ...view.Item) {
		item := items[len(items)-1]
		h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.ToolUpdated, ItemID: item.ToolID, TurnID: "display",
			Live:   &driver.LiveFrame{Items: items, MessageCount: len(items)},
			Report: &driver.ToolReport{ToolID: item.ToolID, ToolName: item.ToolName, End: true, Details: item.Details}})
	}
	item := view.Item{ID: "tool:call", Role: "tool", ToolName: "worker", ToolID: "call", HasResult: true,
		Text: "original", Details: json.RawMessage(workerExampleLive), MessageIndex: 1}
	for len(p.out) > 0 {
		receiveWindowPatch(t, p)
	}
	result(item)
	patch := receiveWindowPatch(t, p)
	require.That(t, patch.Items != nil && len(patch.Items.Items) == 1, "missing lazy tool patch")
	card := patch.Items.Items[0]
	require.That(t, card.Display != nil && card.ToolSummary && len(card.Details) == 0, "invalid lazy card")
	workerExampleContains(t, card.Display, "cards.go")
	check := childAccessCheck(t, h, proto.WorkerTranscriptParams{ToolID: "call", Task: new(7)})
	check(true)
	byID := proto.WorkerTranscriptParams{ID: childID}
	original, errRead := h.subsessionTask(byID)
	require.That(t, errRead == nil && original.Active && original.toolID == "call", errRead, original)
	binding := original.binding(h.routes.epoch)

	// A separate collection can show the completed tasks without inheriting
	// or changing the binding used by an in-flight read of the original call.
	final := strings.NewReplacer(`"running"`, `"completed"`, `"queued"`, `"completed"`).Replace(workerExampleLive)
	final = strings.Replace(final, `"index":7`, `"index":7,"finishedAt":5000,"result":{"status":"completed","summary":["Cards ported"]}`, 1)
	collected := strings.Replace(final, `{`, `{"finishedAt":5000,"continuation":true,"payload":{"status":"completed","result":"private report"},`, 1)
	collection := view.Item{ID: "tool:collect", Role: "tool", ToolName: "worker", ToolID: "collect", HasResult: true,
		Text: "private output", Details: json.RawMessage(collected), MessageIndex: 2}
	result(item, collection)
	m, e := h.subsessionTask(byID)
	require.That(t, e == nil && m.Active && m.binding(h.routes.epoch) == binding, "collection replaced the live recording", e, m)
	_, denied := h.subsessionTask(proto.WorkerTranscriptParams{ToolID: "collect", Task: new(7)})
	require.That(t, denied != nil && denied.Code == proto.CodeNotFound, denied)
	snap := h.captureSnapshot()
	h.subscribeWindow(&snap, proto.SessionRef{ToolDisplay: true})
	items := snap.Items
	require.That(t, len(items) == 2 && items[1].ToolID == "collect" && items[1].Display != nil, items)
	ack := items[1].Display
	require.That(t, workerExampleText(ack.Title) == "Collected 2 implement", ack.Title)
	require.That(t, ack.Timer != nil && ack.Timer.StartedAt == 1000 && ack.Timer.FinishedAt == 5000, ack.Timer)
	require.That(t, len(ack.Blocks) == 1 && len(ack.Blocks[0].Rows) == 2, ack)
	row := ack.Blocks[0].Rows[0]
	require.That(t, workerExampleText(row.Spans) == "Port worker cards" && row.Timer != nil && row.Timer.FinishedAt == 5000, row)
	workerExampleMarker(t, row, "✓", "success", "completed")
	scope := toolview.Scope{Session: h.id}
	task, recording := workerExampleTaskFor(t, h.display.registry, h.snapshot.Items[1], row, scope)
	require.That(t, recording == nil, recording)
	workerExampleContains(t, task, "Cards ported")
	visible := string(marshal([]any{ack, task}))
	require.That(t, !strings.Contains(visible, "fixture-batch") && !strings.Contains(visible, "private"), visible)

	main := items[0].Display
	require.That(t, main != nil && len(main.Blocks) > 0 && len(main.Blocks[0].Rows) > 0, main)
	require.That(t, workerExampleText(main.Title) == "2 implement", main.Title)
	row = main.Blocks[0].Rows[0]
	require.That(t, row.Open == nil && row.Key == "7" && row.Action != nil && row.Action.Label == "Open task", row)
	task, recording, err := h.display.registry.Named("pi", h.snapshot.Items[0], scope, row.Action.ID)
	require.NoError(t, err)
	require.That(t, task.Container == "inspector" && task.Title == workerExampleText(row.Spans), task)
	require.That(t, recording != nil && recording.Kind == "subsession" && recording.CollapseTools && recording.Task == 7, recording)
	visible = string(marshal([]any{task, recording}))
	require.That(t, !strings.Contains(visible, childID) && !strings.Contains(visible, "audit.transcript"), visible)

	// History, even with the same details, cannot grant access to a new writer.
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
	h.installRouteHistory(session.ProjectedSpan{Items: []view.Item{item}, MessageCount: 1})
	h.publish()
	check(false)
}
