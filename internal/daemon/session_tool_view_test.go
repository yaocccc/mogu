package daemon

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func workerViewReader(t *testing.T) (*handle, *peer) {
	t.Helper()
	// Copy only the compiled example. No Lua manager or running writer.
	s := &Server{}
	s.plugins.views.Store(workerUsageServer(t).plugins.toolViews())
	h := newHandle(s, "", "/fixture")
	bindChildHistory(t, h)
	h.display.registry = s.plugins.toolViews()
	p := &peer{ctx: t.Context()}
	h.subscribeTestPeer(p, proto.SessionRef{ToolDisplay: true})
	return h, p
}

// A subscribed reader may inspect a controller's Pi card, but that
// subscription does not confer access to a live Pi recording.
func controllerToolReader(t *testing.T, h *handle, kind string) {
	t.Helper()
	index := h.s.index
	key := driver.NativeKey{Kind: kind, Namespace: "other", ID: "native", Discriminator: "identity"}
	row, _, err := index.Observe(t.Context(), "other-"+kind, driver.Metadata{Key: key, CWD: "/fixture"})
	require.NoError(t, err)
	h.file, h.logicalID, h.availability = "", row.ID, "available"
	h.coldMember, err = index.CurrentMember(t.Context(), row.ID)
	require.NoError(t, err)
	h.source = h.coldMember.Instance
}

func TestToolViewRecordingBudget(t *testing.T) {
	h, p := workerViewReader(t)
	// This test backend supports recordings; native Pi and the Worker example do not.
	instance, err := h.s.backends.Writer(h.source)
	require.NoError(t, err)
	instance.Capabilities.WorkerTranscript = true
	h.s.backends, err = driver.NewRegistry(instance)
	require.NoError(t, err)
	card, err := toolview.Compile("demo", []byte(`{"driver":["pi"],"tool":"audit",
		"card":{"blocks":[{"kind":"list","each":"details.tasks","row":{"key":".index","spans":"Inspect","on":{"click":{"view":"task","label":"Open"}}}}]},
		"views":{"task":{"each":"details.tasks","key":".index","title":"Audit","blocks":[{"kind":"field","label":"Task","value":{"path":".objective"}}]}}}`))
	require.NoError(t, err)
	reader, err := toolview.CompileTranscript("demo", []byte(`{"driver":["pi"],"tool":"audit","rpc":"demo.transcript",
		"each":"details.tasks","ref":".transcript","index":".index","intro":[{"kind":"text","value":{"path":".objective"}}]}`))
	require.NoError(t, err)
	h.display.registry = toolview.New(card, reader)
	h.s.plugins.views.Store(h.display.registry)
	// The task brief fits alone, but not twice with the recording intro.
	objective := strings.Repeat("x", 40<<10)
	item := view.Item{ID: "parent", Role: "tool", ToolName: "audit", ToolID: "call", Source: "first",
		Details: json.RawMessage(`{"tasks":[{"index":0,"objective":"` + objective + `","transcript":{"version":1,"id":"00000000-0000-4000-8000-000000000001"}}]}`)}
	h.snapshot.Items = []view.Item{item}
	req := proto.ToolViewParams{Session: h.id, BindingEpoch: new(uint64), Item: item.ID, Target: h.toolDisplay(item).Blocks[0].Rows[0].Action.ID}
	read := func(recording bool) {
		t.Helper()
		data, err := h.readToolView(p, req)
		require.NoError(t, err)
		t.Logf("recording=%t result=%d", recording, len(data))
		require.That(t, len(data) <= 64<<10, len(data))
		var result proto.ToolViewResult
		require.NoError(t, json.Unmarshal(data, &result))
		require.That(t, (result.Transcript != nil) == recording)
		if !recording {
			got := workerExampleText(workerExampleBlock(t, &result.Open, "Task").Spans)
			require.Thatf(t, got == objective, "objective: got %d bytes, want %d", len(got), len(objective))
		}
	}
	read(false) // A recording descriptor in history alone is not an action.
	openChildWriter(t, h, h.coldMember.Key)
	req.BindingEpoch = new(h.routes.epoch)
	h.state.Items = h.snapshot.Items
	read(false) // A writer without an occurrence grant cannot expose it either.
	h.observeToolReports(item.ToolName, item.ToolID, item.Details)
	read(true)
	h.snapshot.Items[0].ToolID = ""
	read(false)
	h.snapshot.Items[0] = item
	require.NoError(t, h.routes.writer.Close())
	h.phase, h.routes.writer = proto.PhaseCold, nil
	read(false) // the native history is still readable after writer release
	controllerToolReader(t, h, "pi")
	read(false)
}

func TestToolViewWorkerSnapshotLimits(t *testing.T) {
	h, p := workerViewReader(t)
	item := view.Item{ID: "parent", Role: "toolResult", ToolName: "worker", ToolID: "call"}
	window := func(activities string) view.Item {
		t.Helper()
		item.Details = json.RawMessage(`{"kind":"worker-ui","tasks":[{"index":0,"activities":[` + activities + `]}]}`)
		require.That(t, json.Valid(item.Details))
		h.snapshot = proto.Snapshot{Revision: h.snapshot.Revision + 1, Items: []view.Item{item}}
		snap := h.snapshot
		h.subs[p] = h.subscribeWindow(&snap, proto.SessionRef{ToolDisplay: true, LazyToolDetails: true, MaxBytes: 64 << 10})
		require.That(t, len(snap.Items) == 1)
		got := snap.Items[0]
		wire := marshal(snap)
		t.Logf("details=%d snapshot=%d", len(item.Details), len(wire))
		require.That(t, wire != nil && len(wire) <= 64<<10 && !strings.Contains(string(wire), `"PAST"`))
		require.That(t, got.ToolSummary && got.ID == item.ID && got.ToolID == item.ToolID && got.ToolName == item.ToolName)
		require.That(t, got.DeferredBytes == 0 && got.Details == nil && h.subs[p].chunk == nil)
		return got
	}
	const tail = `{"id":"a46"},{"id":"a47"},{"id":"a48"},{"id":"a49"},{"id":"a50","label":"latest"}`
	history := func(n int) string { return strings.Repeat(`{"detail":"PAST"},`, n-5) + tail }
	card := window(history(50)).Display
	require.That(t, card != nil && len(marshal(card)) <= 8<<10 && card.Detail == nil)
	row := card.Blocks[0].Rows[0]
	require.That(t, row.Action != nil && strings.TrimSpace(workerExampleText(row.Hint)) == "latest")
	req := proto.ToolViewParams{Session: h.id, BindingEpoch: new(uint64), Item: item.ID, Target: row.Action.ID}
	data, err := h.readToolView(p, req)
	require.NoError(t, err)
	t.Logf("card=%d request_params=%d result=%d", len(marshal(card)), len(marshal(req)), len(data))
	require.That(t, len(data) <= 64<<10 && !strings.Contains(string(data), `"PAST"`) && h.subs[p].chunk == nil)
	var result proto.ToolViewResult
	require.NoError(t, json.Unmarshal(data, &result))
	list := workerExampleBlock(t, &result.Open, "")
	require.That(t, list.Omitted == 45 && len(list.Rows) == 5)
	for i, key := range []string{"a46", "a47", "a48", "a49", "a50"} {
		require.That(t, list.Rows[i].Key == key, i)
	}

	// 100k compact rows fit in 2 MiB but exceed the node cap. A single
	// 5 MiB detail exceeds the byte cap before the JSON parser runs.
	// Keep the lazy raw entry, and never replay the previous task action.
	for _, activities := range []string{history(100_000), `{"detail":"` + strings.Repeat("x", 5<<20) + `"}`} {
		require.That(t, window(activities).Display == nil)
		data, err := h.readToolView(p, req)
		failure, ok := err.(*proto.Error)
		require.That(t, ok && failure.Code == proto.CodeNotFound && data == nil && h.subs[p].chunk == nil, err)
	}
}

func TestToolViewActorRevalidatesParentAndRegistry(t *testing.T) {
	s := workerUsageServer(t)
	h := newHandle(s, "", "/fixture")
	bindChildHistory(t, h)
	s.handles = map[string]*handle{h.id: h}
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 1)}
	h.subscribeTestPeer(p, proto.SessionRef{ToolDisplay: true})
	w := h.subs[p]
	item := view.Item{ID: "parent", Role: "tool", ToolName: "worker", ToolID: "call", Source: "first", Details: json.RawMessage(workerExampleLive)}
	h.snapshot = proto.Snapshot{Revision: 3, Items: []view.Item{item}}
	h.refreshToolProjection()
	last := h.last
	projected := func() view.Item {
		t.Helper()
		got, n := h.windowItem(0, w.budget, w)
		require.That(t, got.Display != nil && n+2 <= w.budget)
		return got
	}
	req := proto.ToolViewParams{Session: h.id, BindingEpoch: new(uint64), Item: item.ID, Target: projected().Display.Blocks[0].Rows[0].Action.ID}
	read := func(code string) proto.ToolViewResult {
		t.Helper()
		require.NoError(t, s.dispatchSession(p, proto.Frame{ID: 1, Method: proto.MethodSessionToolView, Params: marshal(req)}))
		require.That(t, h.takeDelivered() && len(p.out) == 1)
		var reply proto.Frame
		require.NoError(t, json.Unmarshal((<-p.out).data, &reply))
		require.That(t, h.last == last && h.snapshot.Revision == 3 && h.snapshot.Items[0].Display == nil && h.subs[p] == w)
		var r proto.ToolViewResult
		if code != "" {
			require.That(t, reply.Error != nil && reply.Error.Code == code && reply.Result == nil, reply.Error)
		} else {
			require.That(t, reply.Error == nil, reply.Error)
			require.NoError(t, json.Unmarshal(reply.Result, &r))
		}
		return r
	}
	h.snapshot.Items = append(h.snapshot.Items, view.Item{ID: item.ID, Role: "assistant"})
	read(proto.CodeNotFound)
	h.snapshot.Items = h.snapshot.Items[:1]
	h.snapshot.Items[0].Role = "assistant"
	read(proto.CodeNotFound)
	h.snapshot.Items[0] = item
	h.routes.transition.Store(true)
	read(proto.CodeNotFound)
	h.routes.transition.Store(false)
	h.routes.cleanupFenced = true
	read(proto.CodeNotFound)
	h.routes.cleanupFenced = false
	controllerToolReader(t, h, "pi")
	member := h.coldMember
	h.coldMember.Key.ID = "stale"
	read(proto.CodeNotFound)
	h.coldMember = member
	r := read("")
	require.That(t, r.Open.Title == "Port worker cards" && r.Transcript == nil)
	controllerToolReader(t, h, "codex")
	read(proto.CodeNotFound)
	piTarget := req.Target
	req.Target = projected().Display.Blocks[0].Rows[0].Action.ID
	r = read("")
	require.That(t, r.Open.Title == "Port worker cards" && r.Transcript == nil)
	req.Target = piTarget
	controllerToolReader(t, h, "pi")
	s.plugins.views.Store(displayRegistry(t)) // before the actor gets the reload wakeup
	read(proto.CodeNotFound)

	card, err := toolview.Compile("budget", []byte(`{"driver":["pi"],"tool":"report","card":{"blocks":[{"kind":"button","key":"open","label":"Read","on":{"click":{"view":"report"}}}]},"views":{"report":{"title":"Report","blocks":[{"kind":"output"}]}}}`))
	require.NoError(t, err)
	s.plugins.views.Store(toolview.New(card))
	h.snapshot.Items[0] = view.Item{ID: item.ID, Role: "toolResult", ToolName: "report", Text: strings.Repeat("x", 5<<20)}
	h.refreshToolProjection()
	h.itemSizes = nil
	marker := projected()
	require.That(t, marker.DeferredBytes > w.budget && marker.ID == item.ID)
	req.Target = marker.Display.Blocks[0].Action.ID
	read(proto.CodeUnavailable)
}
