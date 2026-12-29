package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

const contextEntries = `{"id":"system","type":"message","message":{"role":"system","content":"private prompt","toolsAdded":[{"name":"find","description":"Search files","parameters":{"private_schema":true}}]}}
{"id":"side","type":"message","message":{"role":"system","content":"private side"}}
{"id":"user","parentId":"system","type":"message","message":{"role":"user","content":"private user"}}`

func pluginContextFixture(t *testing.T) (*handle, func(plugin.SnapshotSource, string, func()) json.RawMessage) {
	t.Helper()
	h, p := pluginColdFixture(t, "")
	return h, pluginContextRead(t, h, p)
}

func livePluginContextFixture(t *testing.T) (*handle, func(plugin.SnapshotSource, string, func()) json.RawMessage) {
	t.Helper()
	h, p := pluginControllerFixture(t, "")
	return h, pluginContextRead(t, h, p)
}

// Run actor jobs on the test goroutine, inserting a change between the
// capture and the publication check without changing the caller's epoch.
func pluginContextRead(t *testing.T, h *handle, p *peer) func(plugin.SnapshotSource, string, func()) json.RawMessage {
	t.Helper()
	read := h.s.pluginReader(p, proto.PluginRunParams{Session: h.id, BindingEpoch: new(h.routes.epoch)})
	return func(source plugin.SnapshotSource, want string, change func()) json.RawMessage {
		t.Helper()
		var raw json.RawMessage
		var code string
		done := make(chan struct{})
		go func() {
			raw, code = read(t.Context(), "demo", source)
			close(done)
		}()
		for {
			select {
			case job := <-h.jobs:
				job()
				if change != nil {
					change()
					change = nil
				}
			case <-done:
				require.That(t, change == nil && code == want && (raw == nil) == (want != ""), "unexpected snapshot result", code, len(raw))
				return raw
			}
		}
	}
}

func pluginBranch(t *testing.T, key driver.NativeKey, body string) session.ProjectedSpan {
	t.Helper()
	row, err := readRouteSpan(t.Context(), &contextRouteReader{body: body}, key, driver.Span{}, session.WholeRoutePreparation(key, nil))
	require.NoError(t, err)
	return row
}

func TestPluginSessionContextColdPrefix(t *testing.T) {
	const body = `{"type":"message","id":"u","message":{"role":"user","content":"saved"}}
`
	for _, tail := range []string{`{"type":"session","id":"other"}`, `{"type":"message"`, ""} {
		h, read := pluginContextFixture(t)
		key := h.nativeRef.Key
		h.routeContext = nil
		row, err := readRouteSpan(t.Context(), &contextRouteReader{body: body + tail}, key, driver.Span{}, h.routePreparation(key))
		if tail != "" {
			// Cold route opens reject the entire damaged branch rather than
			// granting a preview of the prefix before the bad record.
			require.That(t, errors.Is(err, driver.ErrHistory) && row.RouteContext == nil && len(row.Items) == 0)
			h.availability = "history_unavailable"
			h.publish()
			read(plugin.SnapshotContext, "unavailable", nil)
			read(plugin.SnapshotSession, "unavailable", nil)
			continue
		}
		require.NoError(t, err)
		h.installRouteHistory(row)
		h.publish()
		var got sessionStats
		require.NoError(t, json.Unmarshal(read(plugin.SnapshotContext, "", nil), &got))
		require.That(t, !got.Partial && got.Recorded == nil && got.Groups["user"].Count == 1)
		// A verified prefix can remain displayed after a writer stops
		// without proving its final append.
		h.pendingHistorySeq = 1
		var prefix sessionStats
		require.NoError(t, json.Unmarshal(read(plugin.SnapshotContext, "", nil), &prefix))
		require.That(t, prefix.Partial && prefix.Recorded == nil && prefix.Groups["user"].Count == 1)
	}
}

func TestPluginSessionContext(t *testing.T) {
	h, read := pluginContextFixture(t)
	read(plugin.SnapshotExtension, "not_live", nil)
	for _, phase := range []proto.Phase{proto.PhaseCold, proto.PhaseLive} {
		if phase == proto.PhaseLive {
			h, read = livePluginContextFixture(t)
			h.installRouteHistory(pluginBranch(t, h.nativeRef.Key, strings.Replace(contextEntries, "Search files", "New search", 1)))
			h.publish()
			read(plugin.SnapshotExtension, "unsupported", nil)
		}
		raw := read(plugin.SnapshotContext, "", nil)
		var got sessionStats
		require.NoError(t, json.Unmarshal(raw, &got))
		require.That(t, got.Driver == "pi" && got.Phase == phase && got.Groups["user"].Count == 1 && len(got.Tools) == 0 && !got.Partial)
		r := got.Recorded
		require.That(t, r != nil && len(r.Tools) == 1 && r.Tools[0].Name == "find" && r.Tools[0].Tokens > 0 && r.Categories["tools"] == r.Tools[0].Tokens && r.Categories["calls"] == 0)
		require.That(t, r.Tools[0].Description == map[proto.Phase]string{proto.PhaseCold: "Search files", proto.PhaseLive: "New search"}[phase])
		require.That(t, !bytes.Contains(raw, []byte("private")))
		legacy := read(plugin.SnapshotSession, "", nil)
		got.Recorded = nil
		want, err := json.Marshal(got)
		require.NoError(t, err)
		require.That(t, bytes.Equal(legacy, want), "session grant changed", string(legacy))
	}
}

// Hold a real bounded route read at its actor handoff. A newer event or
// writer can invalidate even a successful read before it reaches the actor.
func pendingPluginHistory(t *testing.T, h *handle, through string) func() {
	t.Helper()
	h.readRouteThrough(through)
	require.That(t, h.routes.history.active())
	apply := <-h.jobs
	h.ops.Wait()
	return apply
}

func TestPluginSessionPiStream(t *testing.T) {
	h, read := livePluginContextFixture(t)
	r := &h.routes
	w := r.writer
	src := w.Source()
	d := pluginRouteDriver(t, h)
	partial := func(stage string) {
		t.Helper()
		raw := read(plugin.SnapshotContext, "", nil)
		require.That(t, bytes.Contains(raw, []byte(`"partial":true`)) && !bytes.Contains(raw, []byte(`"recorded"`)), stage)
		require.That(t, bytes.Equal(raw, read(plugin.SnapshotSession, "", nil)), stage)
	}

	old := h.routeContext
	d.suffix = `
{"id":"reply","parentId":"user","type":"message","message":{"role":"assistant","content":"answer"}}`
	overtaken := pendingPluginHistory(t, h, "reply")
	start := driver.Event{Source: src, Seq: 1, Kind: driver.TurnStarted, State: &driver.StateUpdate{}}
	h.observeRouteHistory(start)
	r.unkeyedStarted = true
	r.turns = map[string][]catalog.Operation{"": {{State: "accepted"}}}
	h.displayUpdate(w, start)
	partial("run started")
	h.displayUpdate(w, driver.Event{Source: src, Seq: 2, Kind: driver.MessageUpdated, TurnID: "run",
		Live: &driver.LiveFrame{MessageCount: 1, Items: []view.Item{{ID: "preview", Role: "assistant", MessageIndex: 1, Text: "answer"}}}})
	require.That(t, old.RecordedContext(src.Key, "user") != nil && len(h.snapshot.Items) > r.stableN)
	partial("streaming")
	overtaken()
	require.That(t, r.tail == "user" && h.pendingHistorySeq == start.Seq, "overtaken read cleared the history gap")
	partial("overtaken read")

	// Even a verified append containing the reply cannot end the run.
	pendingPluginHistory(t, h, "reply")()
	require.That(t, r.tail == "reply" && h.pendingHistorySeq == 0 && h.routeContext.RecordedContext(src.Key, r.tail) != nil)
	partial("full read during run")

	// A skipped frame after that proof opens another gap. Neither the
	// terminal event nor the receipt settling can authenticate its contents.
	h.observeRouteHistory(driver.Event{Source: src, Seq: 3, Kind: driver.TurnDiagnostic})
	h.finishDisplay(driver.Event{Source: src, Seq: 4, Kind: driver.TurnEnded})
	r.unkeyedStarted, r.turns = false, nil
	partial("settled before confirmation")
	stable := driver.Event{Source: src, Seq: 5, Kind: driver.HistoryStable, TurnID: "run", ItemID: "confirmed"}
	h.finishDisplay(stable)
	pendingPluginHistory(t, h, stable.ItemID)()
	require.That(t, r.tail == "reply" && h.pendingHistorySeq == 3)
	partial("failed read")

	// Only declarations on the newly authenticated branch can replace
	// the original tool description, never the transient display.
	d.suffix += `
{"id":"update","parentId":"reply","type":"message","message":{"role":"system","toolsAdded":[{"name":"find","description":"Updated search"}]}}
{"id":"confirmed","parentId":"update","type":"custom"}`
	foreign := pendingPluginHistory(t, h, stable.ItemID)
	replacePluginWriter(t, h)
	foreign()
	r.writer = w
	require.That(t, r.tail == "reply" && h.pendingHistorySeq == 3)
	partial("foreign writer")
	late := pendingPluginHistory(t, h, stable.ItemID)
	r.epoch++
	late()
	r.epoch--
	require.That(t, r.tail == "reply" && h.pendingHistorySeq == 3)
	partial("late epoch")
	pendingPluginHistory(t, h, stable.ItemID)()
	require.That(t, r.tail == stable.ItemID && h.pendingHistorySeq == 0)
	var got sessionStats
	require.NoError(t, json.Unmarshal(read(plugin.SnapshotContext, "", nil), &got))
	require.That(t, !got.Partial && got.Recorded != nil && len(got.Recorded.Tools) == 1 && got.Recorded.Tools[0].Description == "Updated search")
	require.That(t, got.Groups["assistant"].Count == 1)
	require.That(t, !bytes.Contains(read(plugin.SnapshotSession, "", nil), []byte(`"recorded"`)))

	read(plugin.SnapshotContext, "unavailable", func() { clear(h.subs) })
	read(plugin.SnapshotSession, "unavailable", nil)
}

func TestPluginSessionPiHistoryEvents(t *testing.T) {
	h, read := livePluginContextFixture(t)
	w := h.routes.writer
	src := w.Source()
	// Complete a verified, display-free append between the two captures.
	// Collect the history job before a verification job can share its mailbox.
	const checkpoint = `
{"id":"checkpoint","parentId":"user","type":"custom"}`
	pluginRouteDriver(t, h).suffix = checkpoint
	finish := pendingPluginHistory(t, h, "checkpoint")
	checkPartial := func(stage string) {
		t.Helper()
		raw := read(plugin.SnapshotContext, "", nil)
		require.That(t, bytes.Contains(raw, []byte(`"partial":true`)) && !bytes.Contains(raw, []byte(`"recorded"`)) &&
			bytes.Equal(raw, read(plugin.SnapshotSession, "", nil)), stage)
	}
	checkPartial("pending append")
	read(plugin.SnapshotContext, "unavailable", finish)
	require.That(t, h.routes.tail == "checkpoint" && h.routeContext.RecordedContext(src.Key, h.routes.tail) != nil)

	// Native start alone must fence the branch before any display change.
	start := driver.Event{Source: src, Seq: 1, Kind: driver.TurnStarted, State: &driver.StateUpdate{}}
	read(plugin.SnapshotContext, "unavailable", func() { h.observeRouteHistory(start) })
	h.displayUpdate(w, start)
	checkPartial("start")

	// Pi only sends these frames during a run. Observe an external run
	// without a pending receipt, and verify a display-free append after
	// start so only the new frame can make the snapshot partial.
	for _, ev := range []driver.Event{
		{Kind: driver.MessageUpdated, Live: pluginLiveFrame(view.Item{Role: "assistant", Running: true})},
		{Kind: driver.MessageUpdated, Live: pluginLiveFrame(view.Item{Role: "assistant", Text: "a", Running: true})},
		{Kind: driver.UserUpdated, Live: pluginLiveFrame(view.Item{Role: "user", Text: "next"})},
		{Kind: driver.ToolUpdated, Live: pluginLiveFrame(view.Item{Role: "tool", ToolID: "t", ToolName: "find", Running: true})},
		{Kind: driver.ToolUpdated, Live: pluginLiveFrame(view.Item{Role: "tool", ToolID: "t", ToolName: "find", Running: true, Text: "partial"})},
		{Kind: driver.ToolUpdated, Live: pluginLiveFrame(view.Item{Role: "tool", ToolID: "t", ToolName: "find", HasResult: true})},
	} {
		h, p, event := watchPluginContext(t)
		read = pluginContextRead(t, h, p)
		event(driver.Event{Kind: driver.TurnStarted, State: &driver.StateUpdate{}})()
		pluginRouteDriver(t, h).suffix = checkpoint
		h.readRouteThrough("checkpoint")
		require.That(t, h.routes.history.active())
		(<-h.jobs)()
		// A nested tool is not part of the visible transcript.
		event(driver.Event{Kind: driver.ToolUpdated, TurnID: "run", Live: &driver.LiveFrame{
			ParentToolID: "outer", Items: []view.Item{{Role: "tool", ToolID: "nested"}},
		}})()
		var before sessionStats
		require.NoError(t, json.Unmarshal(read(plugin.SnapshotContext, "", nil), &before))
		require.That(t, h.observingRun() && h.routes.tail == "checkpoint" && !before.Partial && before.Recorded != nil && len(before.Tools) == 0, ev.Kind)
		ev.TurnID = "run"
		read(plugin.SnapshotContext, "unavailable", event(ev))
		require.That(t, len(h.snapshot.Items) == h.routes.stableN+1 && h.snapshot.Items[h.routes.stableN].Role == ev.Live.Items[0].Role, ev.Kind)
		checkPartial(string(ev.Kind))
	}
}

// Return each controller event's actor job so it can run between captures.
func watchPluginContext(t *testing.T) (*handle, *peer, func(driver.Event) func()) {
	t.Helper()
	h, p := pluginColdFixture(t, "")
	d := pluginRouteDriver(t, h)
	fake := &streamBenchDriver{Fake: d.Driver.(*drivertest.Fake)}
	d.Driver = fake
	w, err := h.routes.controller.Open(t.Context(), h.s.backends, h.source, driver.OpenRequest{
		Epoch: 1, CWD: h.state.Cwd, Resume: &h.nativeRef.Key,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = w.Close()
		h.ops.Wait()
	})
	h.routes.writer, h.routes.epoch, h.phase = w, w.Source().Epoch, proto.PhaseLive
	h.watchRoute(w)
	(<-h.jobs)() // IdentityReady
	h.publish()
	return h, p, func(ev driver.Event) func() {
		t.Helper()
		require.NoError(t, fake.Emit(fake.binding, ev))
		return <-h.jobs
	}
}

func TestPluginSessionPiCompaction(t *testing.T) {
	for _, compacting := range []bool{true, false} {
		t.Run(fmt.Sprintf("compacting=%t", compacting), func(t *testing.T) {
			testPluginPiCompaction(t, compacting)
		})
	}
}

func testPluginPiCompaction(t *testing.T, compacting bool) {
	h, p, event := watchPluginContext(t)
	read := pluginContextRead(t, h, p)
	for _, ev := range []driver.Event{
		{Kind: driver.StateUpdated, State: &driver.StateUpdate{Panel: &driver.PanelUpdate{Kind: "status", Key: "test", Text: "ready"}}},
		{Kind: driver.NameUpdated, Text: "rename", State: &driver.StateUpdate{}},
		{Kind: driver.StateUpdated, State: &driver.StateUpdate{Thinking: new("medium")}},
	} {
		event(ev)()
	}
	m := h.snapshot.Meta
	require.That(t, m.NativeName == "rename" && m.Statuses["test"] == "ready" && m.Thinking == "medium")
	var got sessionStats
	require.NoError(t, json.Unmarshal(read(plugin.SnapshotContext, "", nil), &got))
	require.That(t, !got.Partial && got.Recorded != nil && len(got.Tools) == 0, "non-transcript events invalidated the branch")

	// Either edge may be the first observed event. A revision change can
	// reject an in-flight read, but must not be the only protection.
	edge := func(active bool) func() {
		return event(driver.Event{Kind: driver.StateUpdated, State: &driver.StateUpdate{Compacting: &active}})
	}
	read(plugin.SnapshotContext, "unavailable", edge(compacting))
	raw := read(plugin.SnapshotContext, "", nil)
	require.That(t, bytes.Contains(raw, []byte(`"partial":true`)) && !bytes.Contains(raw, []byte(`"recorded"`)) &&
		bytes.Equal(raw, read(plugin.SnapshotSession, "", nil)), "standalone compaction exposed the old branch")
	require.That(t, h.snapshot.Meta.Compacting == compacting && h.pendingHistorySeq != 0 && h.routeContext.RecordedContext(h.nativeRef.Key, h.routes.tail) == nil)
	if compacting {
		pending := h.pendingHistorySeq
		edge(false)()
		require.That(t, !h.snapshot.Meta.Compacting && h.pendingHistorySeq > pending)
	}
	pluginRouteDriver(t, h).suffix = `
{"type":"compaction","id":"compact","parentId":"user","firstKeptEntryId":"user","summary":"four","systemMessage":{"role":"system","toolsAdded":[{"name":"read","description":"Open a file"}]}}`
	event(driver.Event{Kind: driver.HistoryStable, ItemID: "compact", TurnID: "proof"})()
	require.That(t, h.routes.history.active())
	(<-h.jobs)()
	var recovered sessionStats
	require.NoError(t, json.Unmarshal(read(plugin.SnapshotContext, "", nil), &recovered))
	require.That(t, h.routes.tail == "compact" && h.pendingHistorySeq == 0 && !recovered.Partial && recovered.Recorded != nil &&
		len(recovered.Recorded.Tools) == 1 && recovered.Recorded.Tools[0].Name == "read", "verified compaction did not replace the recorded branch")
}

// Exercise the Pi pump as well as the actor. In the delayed case get_entries
// captures the reply, but a second get_commands releases it only after the
// actor has processed both compaction edges. The old prefix stays readable.
func TestPluginSessionPiCompactionProof(t *testing.T) {
	const script = `import json, os, sys
path = sys.argv[sys.argv.index('--session') + 1]
assert os.path.commonpath([os.getcwd(), os.path.realpath(path)]) == os.getcwd()
entries = [json.loads(line) for line in sys.argv[1].splitlines()]
with open(path, 'w') as f:
    print(json.dumps(dict(type='session', version=3, id='native', cwd=os.getcwd())), file=f)
    print(sys.argv[1], file=f)
def emit(event):
    print(json.dumps(event), flush=True)
def append(entry):
    entries.append(entry)
    with open(path, 'a') as f:
        print(json.dumps(entry), file=f)
def compact():
    emit(dict(type='compaction_start'))
    append(dict(type='compaction', id='compact', parentId=entries[-1]['id'], firstKeptEntryId='user',
                summary='four', systemMessage=dict(role='system', toolsAdded=[dict(name='read', description='Open a file')])))
    emit(dict(type='compaction_end'))
held = None
for line in sys.stdin:
    q = json.loads(line)
    kind = q['type']
    r = dict(type='response', id=q['id'], command=kind, success=True, data={})
    if kind == 'get_state':
        r['data'] = dict(sessionFile=path, sessionId='native')
    elif kind == 'compact':
        compact()
    elif kind == 'get_commands':
        r['data'] = dict(commands=[])
        if held:
            emit(held)
        else:
            emit(dict(type='agent_start'))
            append(dict(type='message', id='reply', parentId='user', message=dict(role='assistant', content='answer')))
            emit(dict(type='agent_settled'))
    elif kind == 'get_entries':
        r['data'] = dict(leafId=entries[-1]['id'], entries=entries.copy())
        if entries[-1]['id'] == 'reply':
            held = r
            compact()
            continue
    emit(r)
`
	for _, delayed := range []bool{false, true} {
		t.Run(fmt.Sprintf("delayed=%t", delayed), func(t *testing.T) {
			h, p := pluginColdFixture(t, "")
			root := t.TempDir()
			fake := filepath.Join(root, "pi.py")
			require.NoError(t, os.WriteFile(fake, []byte(script), 0600))
			d, err := newNativePi(root, "python3", fake, contextEntries)
			require.NoError(t, err)
			h.s.backends, err = driver.NewRegistry(driver.Instance{ID: h.source, Kind: "pi", Driver: d, Health: driver.Ready})
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			w, err := h.routes.controller.Open(ctx, h.s.backends, h.source, driver.OpenRequest{Epoch: 1, CWD: root})
			require.NoError(t, err)
			t.Cleanup(func() { _ = w.Close(); h.ops.Wait() })
			key := w.Source().Key
			row, _, err := h.s.index.Observe(ctx, h.source, driver.Metadata{Key: key, CWD: root})
			require.NoError(t, err)
			h.logicalID, h.nativeRef.Key, h.state.Cwd, h.routeContext = row.ID, key, root, nil
			span, err := readRouteSpan(ctx, d, key, driver.Span{}, h.routePreparation(key))
			require.NoError(t, err)
			h.installRouteHistory(span)
			h.routes.writer, h.routes.epoch, h.phase = w, 1, proto.PhaseLive
			h.watchRoute(w)
			h.publish()
			initial := h.sessionRead(p, 1).stamp
			require.That(t, h.routes.tail == "user" && !initial.partial && initial.recorded != nil &&
				len(initial.recorded.Tools) == 1 && initial.recorded.Tools[0].Name == "find", "initial branch", h.routes.tail, initial.revision, initial.partial)
			if delayed {
				_, err = w.Commands(ctx)
			} else {
				err = w.Compact(ctx, "")
			}
			require.NoError(t, err)
			started, ended := false, false
			for h.routes.tail != "compact" {
				select {
				case job := <-h.jobs:
					job()
				case <-ctx.Done():
					t.Fatalf("no verified compaction: started=%t ended=%t pending=%d tail=%s", started, ended, h.pendingHistorySeq, h.routes.tail)
				}
				if h.snapshot.Meta.Compacting {
					started = true
				} else if started && !ended {
					ended = true
					if delayed {
						_, err = w.Commands(ctx)
						require.NoError(t, err)
					}
				}
				if started && h.routes.tail != "compact" {
					b := h.sessionRead(p, 1).stamp
					require.That(t, h.pendingHistorySeq != 0 && b.partial && b.recorded == nil, "stale proof", h.routes.tail, h.pendingHistorySeq, b.partial, b.recorded != nil)
				}
			}
			b := h.sessionRead(p, 1).stamp
			require.That(t, ended && h.pendingHistorySeq == 0 && !b.partial && b.recorded != nil && len(b.recorded.Tools) == 1 && b.recorded.Tools[0].Name == "read")
		})
	}
}

func pluginLiveFrame(item view.Item) *driver.LiveFrame {
	item.ID, item.MessageIndex = "live", 1
	return &driver.LiveFrame{MessageCount: 1, Items: []view.Item{item}}
}

func TestPluginSessionContextPrivateNames(t *testing.T) {
	h, read := pluginContextFixture(t)
	// Names hidden from the declaration list must not reappear as observed
	// usage or model labels.
	h.installRouteHistory(pluginBranch(t, h.nativeRef.Key, `{"id":"s","type":"message","message":{"role":"system","toolsAdded":[{"name":"ghp_12345678"},{"name":"sk-123456789"},{"name":"find","description":"Connect to 10.23.45.67:8443"},{"name":"grep","description":"Never logs tokens; v1.2.3 via [::1]:80"},{"name":"ls","description":"Lists entries. Does not print tokens."}]}}`))
	h.snapshot.Items = []view.Item{{Role: "tool", ToolName: "ghp_12345678", EstimatedTokens: 1}, {Role: "tool", ToolName: "sk-123456789", EstimatedTokens: 1}, {Role: "tool", ToolName: "ls", EstimatedTokens: 1}}
	h.routes.stableN = len(h.snapshot.Items)
	for _, model := range []string{"sk-123456789", "10.23.45.67:8443"} {
		h.snapshot.Meta.Model.ID = model
		raw := read(plugin.SnapshotContext, "", nil)
		for _, hidden := range []string{"ghp_", "sk-", "12345678", "10.23", "8443", "::1"} {
			require.That(t, !bytes.Contains(raw, []byte(hidden)), "private text disclosed", hidden)
		}
		var got sessionStats
		require.NoError(t, json.Unmarshal(raw, &got))
		require.That(t, got.Partial && got.Model == "" && len(got.Tools) == 2 && got.Tools[0].Name == "" && got.Tools[0].Count == 2 && got.Tools[1].Name == "ls")
		r := got.Recorded
		require.That(t, r != nil && r.Partial && len(r.Tools) == 3 && r.Tools[0].Name == "find" && r.Tools[0].Description == "" && r.Tools[1].Description == "")
		require.That(t, r.Tools[2].Name == "ls" && r.Tools[2].Description == "Lists entries. Does not print tokens.")
	}
	h.snapshot.Meta.Model.ID = "claude-sonnet-4-5-20250929"
	var got sessionStats
	require.NoError(t, json.Unmarshal(read(plugin.SnapshotContext, "", nil), &got))
	require.That(t, got.Model == "claude-sonnet-4-5-20250929")
}

func TestPluginSessionContextFences(t *testing.T) {
	h, read := pluginContextFixture(t)
	// Change only the cached branch, keeping the same writer, key, tail,
	// revision and epoch. The new branch no longer declares the tool.
	sibling := pluginBranch(t, h.nativeRef.Key, strings.Replace(contextEntries, `"parentId":"system"`, `"parentId":"side"`, 1))
	require.That(t, sibling.History.Through == h.routes.tail)
	read(plugin.SnapshotContext, "unavailable", func() { h.routeContext = sibling.RouteContext })
	var side sessionStats
	require.NoError(t, json.Unmarshal(read(plugin.SnapshotContext, "", nil), &side))
	require.That(t, side.Recorded != nil && side.Recorded.Categories["system"] > 0 && len(side.Recorded.Tools) == 0)
	read(plugin.SnapshotContext, "unavailable", func() { h.state.ID = "other" })

	for _, change := range []string{"foreign owner", "anonymous", "gap", "no system"} {
		t.Run(change, func(t *testing.T) {
			h, read := pluginContextFixture(t)
			switch change {
			case "foreign owner":
				key := h.nativeRef.Key
				key.Namespace = "other"
				h.routeContext = pluginBranch(t, key, contextEntries).RouteContext
				require.That(t, h.routeContext.RecordedContext(key, h.routes.tail) != nil)
			case "anonymous":
				h.state.ID, h.snapshot.Meta.NativeID = "", ""
				read(plugin.SnapshotContext, "unavailable", nil)
				read(plugin.SnapshotSession, "unavailable", nil)
				return
			case "gap":
				h.pendingHistorySeq = 1
			case "no system":
				h.installRouteHistory(pluginBranch(t, h.nativeRef.Key, `{"type":"message","id":"u","message":{"role":"user","content":"text"}}`))
				h.publish()
			}
			raw := read(plugin.SnapshotContext, "", nil)
			require.That(t, bytes.Equal(raw, read(plugin.SnapshotSession, "", nil)) && !bytes.Contains(raw, []byte(`"recorded"`)))
			require.That(t, bytes.Contains(raw, []byte(`"partial":true`)) == (change == "gap"))
		})
	}
}

func loadContextLimitTools(t *testing.T, h *handle, clipped bool) []driver.ContextTool {
	t.Helper()
	defs := make([]driver.ContextTool, 64)
	for i := range defs {
		name := fmt.Sprintf("%s%02d", strings.Repeat("a.", 63), i)
		defs[i] = driver.ContextTool{Name: name, Description: strings.Repeat("<>&", 171)[:512]}
	}
	if clipped {
		defs[0].Description += " clipped"
	}
	encoded, err := json.Marshal(defs)
	require.NoError(t, err)
	h.installRouteHistory(pluginBranch(t, h.nativeRef.Key, `{"id":"s","type":"message","message":{"role":"system","toolsAdded":`+string(encoded)+`}}`))
	return defs
}

func TestPluginSessionContextSize(t *testing.T) {
	h, read := pluginContextFixture(t)
	loadContextLimitTools(t, h, true)
	var items []view.Item
	for i := range 64 {
		items = append(items, view.Item{Role: "tool", ToolName: fmt.Sprintf("%s%02d", strings.Repeat("a.", 47), i)})
	}
	h.snapshot.Items = append(items, view.Item{Role: "tool", ToolName: "extra"})
	h.routes.stableN = len(h.snapshot.Items)
	raw := read(plugin.SnapshotContext, "", nil)
	require.That(t, len(raw) <= 128<<10, "oversized Lua input", len(raw))
	var got sessionStats
	require.NoError(t, json.Unmarshal(raw, &got))
	require.That(t, got.Partial && len(got.Tools) == 65 && got.Recorded != nil && !got.Recorded.Partial && len(got.Recorded.Tools) == 64)
	require.That(t, reflect.DeepEqual(got.Recorded, h.routeContext.RecordedContext(h.nativeRef.Key, h.routes.tail)))
	require.That(t, strings.HasSuffix(got.Recorded.Tools[0].Description, "…"))
	for _, d := range got.Recorded.Tools {
		require.That(t, len(d.Name) == 128 && len(d.Description) == 512)
	}
}

func TestPluginOpenContextLimits(t *testing.T) {
	// Exercise both encoders: Lua receives unescaped descriptions, but the
	// final wire view pays for every HTML escape, including repeated spans.
	h, read := pluginContextFixture(t)
	defs := loadContextLimitTools(t, h, false)
	h.snapshot.Items = nil
	for i := range 65 {
		name := fmt.Sprintf("%s%02d", strings.Repeat("b.", 47), i)
		h.snapshot.Items = append(h.snapshot.Items, view.Item{Role: "tool", ToolName: name, EstimatedTokens: 12345})
	}
	h.routes.stableN = len(h.snapshot.Items)
	raw := read(plugin.SnapshotContext, "", nil)

	// Check escaping and size limits, not scheduler latency under -race.
	synctest.Test(t, func(t *testing.T) { checkContextLimits(t, raw, defs) })
}

func checkContextLimits(t *testing.T, raw json.RawMessage, defs []driver.ContextTool) {
	dir := t.TempDir()
	const script = `return {id="limits", description="Test", onLoad=function(api)
		api.command("list", function(ctx)
			local defs, calls = {}, {}
			for i, tool in ipairs(ctx.data.recorded.tools) do
				defs[i] = {text=tool.name, blocks={{kind="text", text=tool.description}}}
			end
			for i, tool in ipairs(ctx.data.tools) do calls[i] = {text=tool.name or "Grouped"} end
			ctx:open({kind="modal", title="Tools", blocks={{kind="list", rows=defs}, {kind="list", rows=calls}}})
		end, {snapshot="context"})
	end}`
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "limits.lua"), []byte(script), 0600))
	m := plugin.New(dir, nil)
	t.Cleanup(m.Close)
	require.NoError(t, m.Reload([]string{"limits"}))
	result, err := m.RunWithSnapshot(t.Context(), "limits.list", "", func(_ context.Context, _ string, source plugin.SnapshotSource) (json.RawMessage, string) {
		require.That(t, source == plugin.SnapshotContext)
		return raw, ""
	})
	require.NoError(t, err)
	var open view.PluginView
	require.NoError(t, json.Unmarshal([]byte(result.Open), &open))
	require.That(t, len(result.Open) <= 256<<10, len(result.Open))
	items := append(open.Blocks[0].Rows, open.Blocks[1].Rows...)
	require.That(t, len(items) == 129 && items[128].Spans[0].Text == "Grouped", len(items))
	for i, def := range defs {
		desc := items[i].Blocks[0]
		require.That(t, items[i].Spans[0].Text == def.Name && desc.Text == def.Description && desc.Spans == nil, i)
	}
}
