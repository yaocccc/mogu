//go:build linux

package daemon_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func readNamedView(t *testing.T, w *wire, req proto.ToolViewParams) (proto.ToolViewResult, string) {
	t.Helper()
	frame := w.readWireReply(w.send(proto.MethodSessionToolView, req))
	require.That(t, frame.Error == nil && len(frame.Result) <= 64<<10, frame.Error, len(frame.Result))
	var result proto.ToolViewResult
	require.NoError(t, json.Unmarshal(frame.Result, &result))
	return result, string(frame.Result)
}

func TestToolViewWorkerOverWire(t *testing.T) {
	f, w, other, i := workerReaders(t)
	op := w.turn(i, "/mogu-worker")
	w.waitCompleted(t, &op, op.OperationID, 5*time.Second, "worker reports available")
	s := callResult[proto.Snapshot](w, proto.MethodSessionSubscribe, proto.SessionRef{
		Session: i.Session, ToolDisplay: true, MaxBytes: 65536, LazyToolDetails: true,
	})
	item, ok := toolItem(s.Items, "worker")
	require.That(t, ok && item.ToolSummary && len(item.Details) == 0 && item.ToolID != "" && item.ID != item.ToolID)
	require.That(t, !s.Meta.Actions.WorkerTranscript && item.Display != nil && len(item.Display.Blocks) == 1, s.Meta.Actions, item)
	rows := item.Display.Blocks[0].Rows
	require.That(t, item.Display.GenericDetail && item.Display.Detail == nil && len(rows) == 2, item.Display)
	for _, row := range rows {
		require.That(t, row.Action != nil && row.Open == nil, row)
	}
	req := proto.ToolViewParams{Session: i.Session, BindingEpoch: &s.Meta.BindingEpoch, Item: item.ID, Target: rows[1].Action.ID}
	other.fails(proto.CodeNotFound, proto.MethodSessionToolView, req)
	other.snapshot(i.Session)
	other.fails(proto.CodeNotFound, proto.MethodSessionToolView, req)
	full := callResult[proto.Snapshot](other, proto.MethodSessionSubscribe, proto.SessionRef{Session: i.Session, ToolDisplay: true})
	parent, ok := toolItem(full.Items, "worker")
	require.That(t, ok && parent.ID == req.Item && parent.ToolID == item.ToolID && !parent.ToolSummary && len(parent.Details) > 0, parent)
	require.That(t, parent.Display != nil && parent.Display.GenericDetail && parent.Display.Detail == nil && len(parent.Display.Blocks) == 1, parent.Display)
	fullRows := parent.Display.Blocks[0].Rows
	require.That(t, len(fullRows) == len(rows), fullRows)
	for j, row := range fullRows {
		require.That(t, row.Action != nil && row.Open == nil && row.Action.ID == rows[j].Action.ID, row)
	}
	for _, p := range []*wire{w, other} {
		r, wireData := readNamedView(t, p, req)
		require.That(t, r.Open.Container == "inspector" && r.Open.Title == "Verify inspector" && r.Transcript == nil, r)
		require.That(t, strings.Contains(wireData, "WORKER_TASK_TWO_DONE") && !strings.Contains(wireData, "WORKER_TASK_ONE_DONE") && !strings.Contains(wireData, "00000000-0000-4000"), wireData)
	}
	for _, field := range []string{"session", "item", "target", "bindingEpoch"} {
		args := map[string]any{"session": i.Session, "item": req.Item, "target": req.Target, "bindingEpoch": s.Meta.BindingEpoch}
		delete(args, field)
		w.fails(proto.CodeBadRequest, proto.MethodSessionToolView, args)
	}
	for _, epoch := range []any{nil, -1, "0"} {
		w.fails(proto.CodeBadRequest, proto.MethodSessionToolView, map[string]any{"session": i.Session, "item": req.Item, "target": req.Target, "bindingEpoch": epoch})
	}
	bad := req
	bad.Session = "unknown"
	w.fails(proto.CodeNotFound, proto.MethodSessionToolView, bad)
	bad = req
	bad.Target = strings.Repeat("x", 33<<10)
	w.fails(proto.CodeBadRequest, proto.MethodSessionToolView, bad)
	bad.Target = strings.Repeat("x", len(req.Target))
	w.fails(proto.CodeNotFound, proto.MethodSessionToolView, bad)
	bad = req
	bad.BindingEpoch = new(s.Meta.BindingEpoch + 1)
	w.fails(proto.CodeNotFound, proto.MethodSessionToolView, bad)
	bad = req
	bad.Item = item.ToolID
	w.fails(proto.CodeNotFound, proto.MethodSessionToolView, bad)
	// Selecting another route keeps both readers bound to the same native cards.
	models := callResult[proto.ModelsResult](other, proto.MethodSessionModels, proto.SessionRef{Session: i.Session})
	idx := slices.IndexFunc(models.Routes, func(r proto.ModelRoute) bool { return r.Model == "fixture-second" })
	require.That(t, idx >= 0)
	other.call(proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: i.Session, RouteID: models.Routes[idx].RouteID, ExpectedSelectionVersion: &full.Meta.SelectionVersion}, nil)
	retained, _ := readNamedView(t, w, req)
	require.That(t, retained.Open.Title == "Verify inspector" && retained.Transcript == nil)
	w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: i.Session}, nil)
	w.fails(proto.CodeNotFound, proto.MethodSessionToolView, req)
	req.Target = rows[0].Action.ID
	r := callResult[proto.ToolViewResult](other, proto.MethodSessionToolView, req)
	require.That(t, r.Open.Title == "Port worker cards" && r.Transcript == nil)
	other.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: i.Session}, nil)
	other.fails(proto.CodeNotFound, proto.MethodSessionToolView, req)
	_, inputs := (edgeFixture{fixture: f}).piCalls(t)
	require.That(t, slices.Equal(inputs, []string{"/mogu-worker"}), inputs)
}

// Use identical native item and call IDs in different sessions. Only the
// session handle distinguishes these two otherwise identical histories.
func coldReview(t *testing.T, w *wire) proto.Snapshot {
	t.Helper()
	// Import native histories without an applied selection. Opening an
	// inspector must not start Pi or require a model change.
	dir := filepath.Join(w.agent, "sessions", "review")
	require.NoError(t, os.MkdirAll(dir, 0700))
	f, err := os.CreateTemp(dir, "review-*.jsonl")
	require.NoError(t, err)
	require.NoError(t, f.Close())
	header := fmt.Sprintf(`{"type":"session","version":3,"id":%q,"cwd":%q}`, filepath.Base(f.Name()), dir)
	body := fmt.Sprintf(`%s
{"type":"message","id":"u","parentId":null,"message":{"role":"user","content":"Review"}}
{"type":"message","id":"calls","parentId":"u","message":{"role":"assistant","content":[{"type":"toolCall","id":"one","name":"review","arguments":{"target":"parser.go","focus":"bounds"}},{"type":"toolCall","id":"two","name":"review","arguments":{}}]}}
{"type":"message","id":"a","parentId":"calls","message":{"role":"toolResult","toolCallId":"one","toolName":"review","details":{"findings":[{"message":"selected issue"}]},"content":[{"type":"text","text":"Report %s"}]}}
{"type":"message","id":"b","parentId":"a","message":{"role":"toolResult","toolCallId":"two","toolName":"review","content":[{"type":"text","text":"Other report"}]}}
{"type":"message","id":"tail","parentId":"b","message":{"role":"assistant","content":[{"type":"text","text":"%s"}]}}
`, header, strings.Repeat("<&>", 30000), strings.Repeat("x", 3800))
	require.NoError(t, os.WriteFile(f.Name(), []byte(body), 0600))
	sid := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{File: f.Name()}).Session.Session
	return callResult[proto.Snapshot](w, proto.MethodSessionSubscribe, proto.SessionRef{Session: sid, ToolDisplay: true})
}

func TestToolViewReviewHistoryAndWriterEpoch(t *testing.T) {
	script, err := os.ReadFile("testdata/tool_report.lua")
	require.NoError(t, err)
	f := extensionFixture(t, "report", script)
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "wire.jsonl"), nil, 0600))
	w := f.connect(t)
	a, b := coldReview(t, w), coldReview(t, w)
	started := starts(t, f.root)
	idx := slices.IndexFunc(a.Items, func(it view.Item) bool { return it.ToolID == "one" && it.HasResult })
	require.That(t, idx >= 0 && a.Items[idx].ID == b.Items[idx].ID && a.Meta.BindingEpoch == 0 && a.Meta.Phase == proto.PhaseCold)
	sid := a.Meta.Session
	s := callResult[proto.Snapshot](w, proto.MethodSessionSubscribe, proto.SessionRef{Session: sid, ToolDisplay: true, MaxBytes: 4096, LazyToolDetails: true})
	require.That(t, s.ItemBase > idx)
	page := callResult[proto.SessionHistoryPage](w, proto.MethodSessionHistory, proto.SessionHistoryParams{Session: sid, Before: s.ItemBase, Revision: s.Revision})
	require.That(t, page.ItemBase <= idx && idx-page.ItemBase < len(page.Items))
	it := page.Items[idx-page.ItemBase]
	require.That(t, it.ToolSummary && it.Details == nil && it.Arguments == nil && len(it.Text) < 300 && it.Display.Plugin == "report")
	req := proto.ToolViewParams{Session: sid, BindingEpoch: &s.Meta.BindingEpoch, Item: it.ID, Target: it.Display.Blocks[2].Action.ID}
	require.That(t, req.Target == a.Items[idx].Display.Blocks[2].Action.ID && req.Target != b.Items[idx].Display.Blocks[2].Action.ID)
	read := func() {
		t.Helper()
		r, wireData := readNamedView(t, w, req)
		require.That(t, r.Transcript == nil && r.Open.Title == "Review report" && len(r.Open.Blocks) == 4 && strings.Contains(wireData, "selected issue"))
		require.That(t, strings.HasPrefix(r.Open.Blocks[3].Text, "Report <&>") && len(r.Open.Blocks[3].Text) > len(it.Text))
	}
	read() // No itemChunk: the inspector must use the complete native item.
	bad := req
	bad.Session = b.Meta.Session
	w.fails(proto.CodeNotFound, proto.MethodSessionToolView, bad)
	bad = req
	second, ok := toolItem(a.Items, "review")
	require.That(t, ok && second.ToolID == "two" && second.ID != it.ID && second.Display != nil)
	bad.Item = second.ID
	w.fails(proto.CodeNotFound, proto.MethodSessionToolView, bad)
	require.That(t, starts(t, f.root) == started, "opening a report started Pi")

	// Activate the cold writer from another connection, retaining the old
	// history card and the original window subscription on this connection.
	other := f.connect(t)
	other.call(proto.MethodSessionCommands, proto.SessionRef{Session: sid}, nil)
	live := other.snapshot(sid)
	require.That(t, live.Meta.BindingEpoch > 0 && live.Meta.Phase == proto.PhaseLive)
	w.fails(proto.CodeNotFound, proto.MethodSessionToolView, req)
	req.BindingEpoch = &live.Meta.BindingEpoch
	read()
}
