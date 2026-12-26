package daemon

import (
	"context"
	"crypto/sha256"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

type historyDraftStore struct{ driver.DraftStore }

func (historyDraftStore) InspectDraftLeaf(_ context.Context, key driver.NativeKey, cwd, leaf string) (driver.Metadata, bool, error) {
	return driver.Metadata{Key: key, CWD: cwd}, leaf == "reply", nil
}

const historyReply = `
{"id":"reply","parentId":"user","type":"message","message":{"role":"assistant","content":"answer"}}`

func TestRouteHistoryDraftPublication(t *testing.T) {
	t.Parallel()
	h, creator := pluginControllerFixture(t, "")
	key := h.routes.writer.Source().Key
	// Use an empty index: this owner hasn't been published yet.
	idx, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	defer idx.Close()
	h.s.index, h.s.byLogical = idx, make(map[string]*handle)
	intent := catalog.Intent{OperationID: "create", Instance: h.source, Kind: key.Kind, Namespace: key.Namespace, CWD: h.state.Cwd}
	draft, err := idx.BeginCreate(t.Context(), intent)
	require.NoError(t, err)
	h.logicalID = draft.ID
	h.creation = &sessionCreation{op: intent.OperationID, instance: h.source, key: key, cwd: intent.CWD, creator: creator, store: historyDraftStore{}}
	d := pluginRouteDriver(t, h)
	d.Driver.(*drivertest.Fake).Seed(key.ID, intent.CWD, "reply", []driver.Record{{ID: "user"}, {ID: "reply", Parent: "user"}})
	d.suffix = historyReply
	before := d.reads
	h.readRouteThrough("earlier")
	h.readRouteThrough("reply")
	require.That(t, !h.routes.history.active() && h.routes.tail == "user", "read started before publication")
	h.probeDraft()
	nextCodexPost(t, h)()
	require.That(t, h.creation == nil && h.s.byLogical[draft.ID] == h && h.routes.history.active(), "publication did not resume history")
	nextCodexPost(t, h)()
	require.That(t, d.reads == before+1 && h.routes.tail == "reply" && h.routeContext.RecordedContext(key, "reply") != nil,
		"publication must read only the latest stable cursor")
}

func TestRouteHistoryPartialRequestTail(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		outcome driver.TurnOutcome
		echo    bool
	}{
		{driver.TurnCompleted, false},
		{driver.TurnInterrupted, false},
		{driver.TurnInterrupted, true},
	} {
		h, _ := pluginControllerFixture(t, "")
		d := pluginRouteDriver(t, h)
		n := h.routes.stableN
		l := &liveProjection{owner: liveCorrelated}
		l.start(h.state.Items, h.state.MessageCount, false)
		frame := driver.LiveFrame{PromptDigest: sha256.Sum256([]byte("question"))}
		if tc.echo {
			frame.PromptDigest = [32]byte{}
			frame.Items = append(frame.Items, view.Item{ID: "echo", Role: "user", MessageIndex: 1, Text: "question"})
		}
		frame.MessageCount = len(frame.Items) + 1
		frame.Items = append(frame.Items, view.Item{ID: "live", Role: "assistant", MessageIndex: frame.MessageCount, Text: "answer"})
		l.setFrame(&frame, h.state.MessageCount)
		src := h.routes.writer.Source()
		h.routes.stream = routeStream{source: src, op: "req", live: l}
		h.showLive(false)
		h.finishDisplay(driver.Event{Source: src, Kind: driver.TurnEnded, OperationID: "req", Outcome: tc.outcome})

		d.suffix = `
{"id":"next","parentId":"user","type":"message","message":{"role":"user","content":"question"}}`
		h.readRouteTail()
		nextCodexPost(t, h)()
		items := h.snapshot.Items[n:]
		require.That(t, h.routes.tail == "next" && len(items) == 2 && items[0].Text == "question" && items[1].Text == "answer" && items[1].MessageIndex == h.state.MessageCount+1, "wrong partial tail", tc, items)

		d.suffix += `
{"id":"final","parentId":"next","type":"message","message":{"role":"assistant","content":"answer"}}`
		h.readRouteTail()
		nextCodexPost(t, h)()
		items = h.snapshot.Items[n:]
		require.That(t, h.routes.tail == "final" && h.routes.stableN == n+2 && len(items) == 2 && items[1].Text == "answer", "duplicated reply", tc, items)
	}
}

func TestRequestHistoryCoversOnlyRecordedReplies(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 70<<10)
	for _, tc := range []struct {
		name, preview, first, second string
	}{
		{"second pending", "first", "first", ""},
		{"first interrupted", "first", "", "second"},
		{"truncated stream", long[:64<<10], long, "second"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := liveDisplayHandle(t)
			tailAccept(h)
			tailStart(h, "a", view.Item{ID: "a", Role: "assistant", MessageIndex: 1, Text: tc.preview})
			tailEnd(h, "", driver.TurnInterrupted)
			tailStart(h, "b", view.Item{ID: "b", Role: "assistant", MessageIndex: 1, Text: "second"})
			tailEnd(h, "", driver.TurnCompleted)
			h.routes.stream.op = "b"
			h.routes.stream.live.parts[0].prompt = sha256.Sum256([]byte("one"))
			h.routes.stream.live.parts[1].prompt = sha256.Sum256([]byte("two"))

			d := session.ProjectedSpan{History: driver.History{Through: "leaf"}}
			add := func(id, role, text string) {
				if text != "" {
					d.MessageCount++
					d.Items = append(d.Items, view.Item{ID: id, Role: role, Text: text, MessageIndex: d.MessageCount})
					d.History.Records = append(d.History.Records, driver.Record{ID: id, Role: role, Text: text})
				}
			}
			add("u1", "user", "one")
			add("a1", "assistant", tc.first)
			add("u2", "user", "two")
			add("a2", "assistant", tc.second)
			h.applyRouteHistory(d, true)
			s := h.snapshot
			require.That(t, h.routes.tail == "leaf" && len(s.Items) == 4 && s.Meta.MessageCount == 4, "unexpected item count", len(s.Items), s.Meta.MessageCount)
			first := tc.first
			if first == "" {
				first = tc.preview
			}
			for i, want := range []string{"one", first, "two", "second"} {
				require.That(t, s.Items[i].Text == want && s.Items[i].MessageIndex == i+1, "wrong item at", i)
			}
		})
	}
}

func TestRouteHistoryTailDuringRead(t *testing.T) {
	t.Parallel()
	h, _ := pluginControllerFixture(t, "")
	d := pluginRouteDriver(t, h)
	d.suffix = historyReply
	before := d.reads
	apply := pendingPluginHistory(t, h, "reply")
	d.suffix += `
{"id":"second","parentId":"reply","type":"message","message":{"role":"assistant","content":"later"}}`
	h.readRouteTail()
	h.readRouteTail()
	apply()
	require.That(t, h.routes.history.active(), "dropped the tail refresh queued during the first read")
	nextCodexPost(t, h)()
	require.That(t, d.reads == before+2 && h.routes.tail == "second" && !h.routes.history.active(), "expected one coalesced refresh to the latest leaf")
}

func TestRouteHistoryRecheck(t *testing.T) {
	t.Parallel()
	h, _ := pluginControllerFixture(t, "")
	d := pluginRouteDriver(t, h)
	d.suffix = historyReply
	before := d.reads
	late := pendingPluginHistory(t, h, "reply")
	h.readRouteThrough("superseded")
	h.observeRouteHistory(driver.Event{Source: h.routes.writer.Source(), Kind: driver.TurnStarted, Seq: 9})
	require.That(t, h.routes.history.active(), "new evidence retired the outstanding read")
	h.readRouteThrough("reply")
	late()
	require.That(t, h.routes.tail == "user" && h.pendingHistorySeq == 9 && h.routes.history.active(), "stale result advanced or suppressed the recheck")
	nextCodexPost(t, h)()
	require.That(t, d.reads == before+2 && h.routes.tail == "reply" && h.pendingHistorySeq == 0, "same cursor not reverified")
}

func TestRouteHistoryDuringRelease(t *testing.T) {
	t.Parallel()
	h, _ := pluginControllerFixture(t, "")
	pluginRouteDriver(t, h).suffix = historyReply
	late := pendingPluginHistory(t, h, "reply")
	_, ok := h.routes.beginRelease()
	require.That(t, ok)
	late()
	require.That(t, !h.routes.history.active() && h.routes.tail == "user" && h.routeContext.RecordedContext(h.nativeRef.Key, "reply") == nil,
		"release allowed late history to advance the display")
}

func TestRouteHistoryLateToolUpdates(t *testing.T) {
	t.Parallel()
	h := liveDisplayHandle(t)
	user := session.Item{ID: "step-0", Role: "user", Text: "prompt", MessageIndex: 1}
	h.installRouteHistory(session.ProjectedSpan{
		History: driver.History{Through: user.ID}, MessageCount: 1, Items: []session.Item{user},
	})
	h.publish()
	apply := func(updates ...session.Item) {
		h.applyRouteHistory(session.ProjectedSpan{
			History: driver.History{Through: user.ID}, UpdatedItems: updates,
		}, true)
	}
	tool := session.Item{ID: "call", Role: "tool", ToolID: "call", Text: "first", HasResult: true, Arguments: []byte(`{"cmd":"pwd"}`)}
	apply(tool)
	tool.Text, tool.Arguments = "done", []byte(`{ }`)
	apply(tool)
	apply(session.Item{ID: tool.ID, Role: "tool", ToolID: tool.ToolID, Running: true})
	apply(session.Item{ID: user.ID, Role: "tool", ToolID: user.ID, HasResult: true})
	items := h.snapshot.Items
	require.That(t, len(items) == 2 && items[0].Role == "user" && items[0].Text == user.Text, items)
	require.That(t, items[1].HasResult && items[1].Text == "done" && string(items[1].Arguments) == `{"cmd":"pwd"}`, items)
	require.That(t, h.snapshot.Meta.MessageCount == 1 && h.routes.tail == user.ID, h.snapshot.Meta)
}

func TestRouteHistoryIncrementalCrossSpanToolUpdate(t *testing.T) {
	t.Parallel()
	h := liveDisplayHandle(t)
	h.installRouteHistory(session.ProjectedSpan{
		History:      driver.History{Through: "step-1-text"},
		MessageCount: 2,
		Items: []session.Item{
			{ID: "step-0", Role: "user", Text: "u1", MessageIndex: 1},
			{ID: "step-1-text", Role: "assistant", Text: "a1", MessageIndex: 2},
			{ID: "call-1", Role: "tool", ToolID: "call-1", ToolName: "run_command", Arguments: []byte(`{"cmd":"ls"}`), Running: true},
		},
		ItemEntries: []string{"step-0", "step-1-text", "step-1"},
	})
	h.publish()

	// Incremental read arrives with step-2-text plus UpdatedItems completing call-1
	// (with empty Arguments so existing Arguments must be preserved).
	h.applyRouteHistory(session.ProjectedSpan{
		History:      driver.History{Through: "step-2-text"},
		MessageCount: 1,
		Items: []session.Item{
			{ID: "step-2-text", Role: "assistant", Text: "a2", MessageIndex: 1},
		},
		ItemEntries: []string{"step-2-text"},
		UpdatedItems: []session.Item{
			{ID: "call-1", Role: "tool", ToolID: "call-1", ToolName: "run_command", Text: "done-ok", Running: false, HasResult: true},
		},
	}, true)

	snap := h.snapshot
	require.That(t, len(snap.Items) == 4 && snap.Meta.MessageCount == 3 && h.routes.tail == "step-2-text", snap.Items, snap.Meta.MessageCount)
	tool := snap.Items[2]
	require.That(t, tool.ID == "call-1" && !tool.Running && tool.HasResult && !tool.Error && tool.Text == "done-ok" && string(tool.Arguments) == `{"cmd":"ls"}`, tool)
	require.That(t, snap.Items[3].ID == "step-2-text" && snap.Items[3].MessageIndex == 3, snap.Items[3])
}
