package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// Direct actor reads use the peer's lifetime, without a command deadline.
func (h *handle) sessionRead(p *peer, epoch uint64) sessionRead {
	return h.sessionReadContext(p.ctx, p, epoch)
}

func pluginColdFixture(t *testing.T, root string) (*handle, *peer) {
	t.Helper()
	index, err := catalog.Open(root, backend.IndexFormat())
	require.NoError(t, err)
	t.Cleanup(func() { index.Close() })
	fake := drivertest.New(drivertest.Config{Kind: "pi", Namespace: "second"})
	key := fake.Seed("native", "/fixture", "", nil)
	d := &contextRouteReader{Driver: fake, body: contextEntries}
	reg, err := driver.NewRegistry(driver.Instance{ID: "second", Kind: "pi", Driver: d, Health: driver.Ready})
	require.NoError(t, err)
	s := &Server{ctx: t.Context(), index: index, backends: reg}
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 32)}
	h := &handle{s: s, id: "h", source: "second", availability: "available", phase: proto.PhaseCold, jobs: make(chan func())}
	s.handles = map[string]*handle{h.id: h}
	row, _, err := index.Observe(t.Context(), h.source, driver.Metadata{Key: key, CWD: "/fixture"})
	require.NoError(t, err)
	h.state.ID, h.state.Cwd, h.logicalID = key.ID, row.CWD, row.ID
	h.nativeRef = catalog.NativeRef{Key: key, Instance: h.source, Availability: h.availability}
	// Keep unrelated presentation jobs off the mailbox used for deterministic captures.
	h.routes.presentation.read = evidenceLoading
	span, err := readRouteSpan(t.Context(), d, key, driver.Span{}, h.routePreparation(key))
	require.NoError(t, err)
	h.installRouteHistory(span)
	h.publish()
	h.subscribeTestPeer(p, proto.SessionRef{})
	return h, p
}

func pluginControllerFixture(t *testing.T, root string) (*handle, *peer) {
	t.Helper()
	h, p := pluginColdFixture(t, root)
	w, err := h.routes.controller.Open(t.Context(), h.s.backends, h.source, driver.OpenRequest{
		Epoch: 1, CWD: h.state.Cwd, Resume: &h.nativeRef.Key,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })
	h.routes.writer, h.routes.epoch, h.phase = w, w.Source().Epoch, proto.PhaseLive
	h.publish()
	return h, p
}

// A different controller can have the same source and epoch. Only the
// writer pointer distinguishes this replacement from the captured writer.
func replacePluginWriter(t *testing.T, h *handle) {
	t.Helper()
	other, _ := pluginControllerFixture(t, "")
	require.That(t, other.routes.writer != h.routes.writer && other.routes.writer.Source() == h.routes.writer.Source())
	h.routes.writer = other.routes.writer
}

func TestPluginSessionPiStart(t *testing.T) {
	t.Parallel()
	h, p := pluginControllerFixture(t, "")
	r := &h.routes
	h.snapshot.Meta.Busy = true
	check := func(partial bool) {
		t.Helper()
		b := h.sessionRead(p, r.epoch).stamp
		require.That(t, b.partial == partial && (b.recorded == nil) == partial)
	}
	r.stopping = true
	check(false)
	r.stopping = false
	r.sending = &routeInput{op: catalog.Operation{State: "registered"}}
	check(false) // Admission alone is busy but cannot have started a turn.
	r.sending.op.State = "send_attempting"
	check(true)
	r.sending = nil
	r.unkeyedStarted = true
	check(true) // Native start before the ACK.
	r.unkeyedStarted = false
	r.turns = map[string][]catalog.Operation{"": {{State: "accepted"}}}
	check(true) // ACK before the start notification.
	old := h.routeContext
	ev := driver.Event{Source: r.writer.Source(), Seq: 2, Kind: driver.TurnDiagnostic}
	h.observeRouteHistory(ev)
	r.turns = nil
	check(true) // Idle after a skipped frame is not a history proof.
	require.That(t, old.RecordedContext(ev.Source.Key, r.tail) != nil && h.routeContext.RecordedContext(ev.Source.Key, r.tail) == nil)
}

func TestPluginSessionRecordedKeyedTurn(t *testing.T) {
	t.Parallel()
	h, p := pluginControllerFixture(t, "")
	r := &h.routes
	before := h.sessionRead(p, r.epoch).stamp
	require.That(t, !before.partial && before.recorded != nil)
	// The recording format does not constrain a receipt to an empty turn ID.
	r.turns = map[string][]catalog.Operation{"turn": {{State: "accepted"}}}
	active := h.sessionRead(p, r.epoch).stamp
	require.That(t, active.partial && active.recorded == nil, "published the prefix during a keyed turn")
	h.observeRouteHistory(driver.Event{Source: r.writer.Source(), TurnID: "turn", Seq: 1, Kind: driver.TurnDiagnostic})
	r.turns = nil
	after := h.sessionRead(p, r.epoch).stamp
	require.That(t, after.partial && after.recorded == nil, "settlement authenticated a skipped frame")
}

func TestPluginSessionProjection(t *testing.T) {
	t.Parallel()
	var r sessionRead
	r.stamp.key.Kind = "codex"
	m := &r.snap.Meta
	m.Session, m.Source, m.NativeID, m.File = "handle", "instance", "native", "/private/file"
	m.Phase = proto.PhaseLive
	require.NoError(t, json.Unmarshal([]byte(`{"id":"model-1.2:fast","baseUrl":"secret","contextWindow":10}`), &m.Model))
	display, err := json.Marshal(m.Model)
	require.NoError(t, err)
	require.That(t, !strings.Contains(string(display), "baseUrl") && !strings.Contains(string(display), "secret"), "private model endpoint exposed")
	m.Stats = view.Stats{ContextTokens: new(0), ContextPercent: new(0.0), ContextWindow: 20, CacheRead: 3, CacheWrite: 4, ToolCalls: 99}
	r.snap.Items = []view.Item{
		{Role: "user", Text: "你好世界", Images: []view.Image{{Data: "private"}}},
		{Role: "assistant", Text: "secret"},
		{Role: "assistant", Thinking: "秘密"},
		{Role: "thinking", Thinking: "12345"},
		{Role: "system", Text: "1234"},
		{Role: "tool", ToolName: "read", ToolID: "private", Text: "好", Arguments: json.RawMessage(`"好"`), Details: json.RawMessage(`"secret"`), Error: true},
		{Role: "tool", ToolName: "read", EstimatedTokens: 6, Running: true},
		{Role: "tool", ToolName: "../private", EstimatedTokens: 2},
		{Role: "tool", ToolName: "server/tool", Arguments: json.RawMessage(`[]`)},
		{Role: "tool", ToolName: "bad\x1b", EstimatedTokens: 1},
		{Role: "tool", ToolName: "first", EstimatedTokens: 3},
	}
	// Compare the entire JSON surface, not just the fields a decoder uses.
	want := `{"driver":"codex","phase":"live","model":"model-1.2:fast","usedTokens":0,"contextPercent":0,
		"contextWindow":20,"cacheRead":3,"cacheWrite":4,"partial":true,"groups":{
		"user":{"count":1,"tokens":1},"assistant":{"count":1,"tokens":2},"thinking":{"count":2,"tokens":3},
		"tool":{"count":6,"tokens":14},"other":{"count":1,"tokens":1}},"tools":[
		{"name":"read","count":2,"tokens":8,"errors":1,"running":1},
		{"name":"first","count":1,"tokens":3,"errors":0,"running":0},
		{"count":3,"tokens":3,"errors":0,"running":0}]}`
	check := func(want string) {
		t.Helper()
		raw, err := r.aggregate(t.Context())
		var got, expected any
		require.Thatf(t, err == nil && json.Unmarshal(raw, &got) == nil && json.Unmarshal([]byte(want), &expected) == nil && reflect.DeepEqual(got, expected), "stats: %s, %v; want %s", raw, err, want)
	}
	check(want)
	r.snap.Items = nil
	r.stamp.key.Kind, m.Phase, m.Model.ID = "bad/driver", proto.PhaseCold, strings.Repeat("a", 97)
	m.Stats = view.Stats{ContextTokens: new(-1), ContextWindow: -1, CacheWrite: -2, Total: 100}
	for _, percent := range []*float64{nil, new(-1.0), new(math.NaN()), new(math.Inf(1))} {
		m.Stats.ContextPercent = percent
		check(`{"phase":"cold","contextWindow":10,"groups":{"user":{"count":0,"tokens":0},"assistant":{"count":0,"tokens":0},
			"thinking":{"count":0,"tokens":0},"tool":{"count":0,"tokens":0},"other":{"count":0,"tokens":0}},"tools":[]}`)
	}
}

func TestPluginSessionLabels(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"read", "model-1.2:fast", "claude-sonnet-4-5-20250929", "gpt-5.1-codex", "gpt-4.1", "qwen2.5-coder:32b", "llama3.1:8b",
		"deepseek-v3.1:671b", "gemini-2.5-pro-preview-05-06", "Qwen3-Coder-480B-A35B-Instruct-FP8", "mcp__github__create_pull_request_review", "ask-question", "v1.2.3"} {
		if sessionLabel(s) != s {
			t.Errorf("common label hidden: %q", s)
		}
	}
	for _, s := range []string{"ghp_12345678", "sk-123456789", "github_pat_123456", "AKIA12345678", "token:abc", "10.23.45.67", "10.23.45.67:8443",
		"localhost:8080", "api.example.com:443", "www.example.com", "fe80::1", "2001:db8:0:0:0:0:0:1", "d41d8cd98f00b204e9800998ecf8427e"} {
		if sessionLabel(s) != "" {
			t.Errorf("private label accepted: %q", s)
		}
	}
}

func TestPluginSessionLimits(t *testing.T) {
	t.Parallel()
	var r sessionRead
	r.snap.Meta.Phase = proto.PhaseCold
	check := func(items []view.Item) sessionStats {
		t.Helper()
		r.snap.Items = items
		raw, err := r.aggregate(t.Context())
		var out sessionStats
		require.Thatf(t, err == nil && len(raw) <= 128<<10 && json.Unmarshal(raw, &out) == nil && out.Partial, "expected bounded partial stats: %.500s, %v", raw, err)
		return out
	}
	items := make([]view.Item, 8193)
	items[0].Role = "user"
	out := check(items)
	require.That(t, out.Groups["user"].Count == 0 && out.Groups["other"].Count == 8192, "did not limit to newest rows")
	out = check([]view.Item{{Role: "user", Text: "a"}, {Role: "tool", ToolName: "read", Text: strings.Repeat("b", 8<<20)}})
	require.That(t, out.Groups["user"].Count == 0 && out.Groups["tool"].Tokens == 2<<20, "incorrect scan budget")
	items = []view.Item{{Role: "tool", ToolName: "invalid name"}}
	for i := range 65 {
		items = append(items, view.Item{Role: "tool", ToolName: "tool" + strconv.Itoa(i), Text: "x"})
	}
	out = check(items)
	require.Thatf(t, len(out.Tools) == 65 && out.Tools[0].Name == "tool64" && out.Tools[64].Name == "" && out.Tools[64].Count == 2, "unexpected overflow buckets: %+v", out.Tools)
	out = check([]view.Item{{Role: "tool", ToolName: "read", EstimatedTokens: math.MaxInt}, {Role: "tool", ToolName: "read", EstimatedTokens: 1}})
	require.That(t, out.Tools[0].Tokens == math.MaxInt && out.Groups["tool"].Tokens == math.MaxInt, "overflow")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	raw, err := r.aggregate(ctx)
	require.That(t, raw == nil && err == context.Canceled, "ignored cancellation")
}

func TestPluginSessionCanceledWhileQueued(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h := &handle{s: &Server{ctx: t.Context()}, jobs: make(chan func())}
	raw, code := h.pluginSession(ctx, &peer{ctx: t.Context()}, 0, plugin.SnapshotSession)
	require.Thatf(t, raw == nil && code == "unavailable", "canceled read: %s, %s", code, raw)
}

func TestPluginSessionBinding(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"cold", "live", "unsubscribe", "revision", "epoch", "writer", "transition", "retired", "disconnect"} {
		t.Run(change, func(t *testing.T) {
			fixture := pluginControllerFixture
			if change == "cold" {
				fixture = pluginColdFixture
			}
			h, p := fixture(t, "")
			ctx, cancel := context.WithCancel(p.ctx)
			defer cancel()
			p.ctx = ctx
			read := pluginContextRead(t, h, p)
			if change == "cold" || change == "live" {
				raw := read(plugin.SnapshotSession, "", nil)
				var got sessionStats
				require.NoError(t, json.Unmarshal(raw, &got))
				require.That(t, got.Driver == "pi" && string(got.Phase) == change && got.Groups["user"].Count == 1 && !got.Partial, string(raw))
				return
			}
			require.That(t, h.sessionRead(p, h.routes.epoch).snap.Revision != 0)
			read(plugin.SnapshotSession, "unavailable", func() {
				switch change {
				case "unsubscribe":
					delete(h.subs, p)
				case "revision":
					h.snapshot.Revision++
				case "epoch":
					h.routes.epoch++
				case "writer":
					replacePluginWriter(t, h)
				case "transition":
					h.routes.nativeMutation.Store(true)
				case "retired":
					h.retired = true
				case "disconnect":
					cancel()
				}
			})
		})
	}
}

func TestPluginSessionTotalBudget(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, p := pluginColdFixture(t, "")
		// Consume a second before the first capture, then withhold the
		// verification job. It must not receive a fresh 1.5 s budget.
		go func() {
			time.Sleep(time.Second)
			(<-h.jobs)()
		}()
		start := time.Now()
		raw, code := h.pluginSession(t.Context(), p, h.routes.epoch, plugin.SnapshotContext)
		require.That(t, raw == nil && code == "unavailable" && time.Since(start) == 1500*time.Millisecond)
	})
}

// A catalog write waiting for a lock used to hold the catalog's only
// connection, and these reads then spent their whole budget on the actor.
func TestPluginSessionReadsDuringCatalogWrite(t *testing.T) {
	t.Parallel()
	root := privateStateDir(t)
	h, sub := pluginControllerFixture(t, root)
	index := h.s.index
	read := h.s.pluginReader(sub, proto.PluginRunParams{Session: h.id, BindingEpoch: new(h.routes.epoch)})
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case job := <-h.jobs:
				job()
			}
		}
	}()
	raw, code := read(t.Context(), "demo", plugin.SnapshotContext)
	require.That(t, raw != nil && code == "", code)

	db, err := sql.Open("sqlite", filepath.Join(root, "sessions", "index.sqlite")+"?_txlock=immediate")
	require.NoError(t, err)
	defer db.Close()
	tx, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer tx.Rollback()
	written := make(chan error, 1)
	go func() { written <- index.Rename(t.Context(), h.logicalID, "test") }()
	// Read for as long as the write waits, so that some read overlaps it.
	for waiting := true; waiting; {
		for _, source := range []plugin.SnapshotSource{plugin.SnapshotContext, plugin.SnapshotSession} {
			raw, code := read(t.Context(), "demo", source)
			require.That(t, raw != nil && code == "", "snapshot waited for a catalog write", source, code)
		}
		select {
		case err := <-written:
			require.That(t, err != nil, "the catalog write was never blocked")
			waiting = false
		default:
		}
	}
}
