package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// Direct actor reads use the peer's lifetime, without a command deadline.
func (h *handle) sessionRead(p *peer, epoch uint64) sessionRead {
	return h.sessionReadContext(p.ctx, p, epoch)
}

func pluginControllerFixture(t *testing.T, root string) (*handle, *peer) {
	t.Helper()
	index, err := catalog.Open(root)
	require.NoError(t, err)
	t.Cleanup(func() { index.Close() })
	d := &contextRouteReader{Driver: drivertest.New(drivertest.Config{Kind: "pi", Namespace: "second"})}
	reg, err := driver.NewRegistry(driver.Instance{ID: "second", Kind: "pi", Driver: d, Health: driver.Ready})
	require.NoError(t, err)
	s := &Server{ctx: t.Context(), index: index, backends: reg}
	p := &peer{ctx: t.Context()}
	p.logical.Store(true)
	h := &handle{s: s, id: "h", logicalOnly: true, source: "second", availability: "available", phase: proto.PhaseLive,
		jobs: make(chan func()), subs: map[*peer]*transcriptWindow{p: {}}}
	s.handles = map[string]*handle{h.id: h}
	w, err := h.routes.controller.Open(t.Context(), reg, h.source, driver.OpenRequest{Epoch: 1, CWD: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { w.Close() })
	key := w.Source().Key
	row, _, err := index.Observe(t.Context(), "second", driver.Metadata{Key: key, CWD: "/fixture"})
	require.NoError(t, err)
	h.routes.writer, h.routes.epoch = w, 1
	h.state.ID, h.logicalID = key.ID, row.ID
	h.coldMember = catalog.Member{Key: key, Instance: h.source, Availability: h.availability}
	h.snapshot.Revision = 1
	h.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: h.id, Phase: h.phase, NativeID: key.ID, LogicalID: row.ID,
		Source: h.source, Availability: h.availability, BindingEpoch: 1}
	span, err := readRouteSpan(t.Context(), d, key, driver.Span{}, h.routePreparation(key))
	require.NoError(t, err)
	h.snapshot.Items = span.Items
	h.routeContext, h.routes.tail, h.routes.stableN = span.RouteContext, span.History.Through, len(span.Items)
	return h, p
}

func TestPluginSessionPiStart(t *testing.T) {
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
	h.observePiRouteHistory(ev)
	r.turns = nil
	check(true) // Idle after a skipped frame is not a history proof.
	require.That(t, old.RecordedContext(ev.Source.Key, r.tail) != nil && h.routeContext.RecordedContext(ev.Source.Key, r.tail) == nil)
}

func TestPluginSessionProjection(t *testing.T) {
	var r sessionRead
	r.stamp.key.Kind = "codex"
	m := &r.snap.Meta
	m.Session, m.Source, m.NativeID, m.File = "handle", "instance", "native", "/private/file"
	m.Phase = proto.PhaseLive
	m.Model = view.ModelInfo{ID: "model-1.2:fast", BaseURL: "secret", ContextWindow: 10}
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
	check([]view.Item{{Role: "history_gap", HistoryGap: "private"}})
	r.stamp.segment = "current"
	out = check([]view.Item{{Role: "tool", SegmentID: "previous"}, {Role: "user", SegmentID: "current"}})
	require.That(t, len(out.Tools) == 0 && out.Groups["user"].Count == 1, "crossed segment boundary")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	raw, err := r.aggregate(ctx)
	require.That(t, raw == nil && err == context.Canceled, "ignored cancellation")
}

func TestPluginSessionCanceledWhileQueued(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h := &handle{s: &Server{ctx: t.Context()}, jobs: make(chan func())}
	raw, code := h.pluginSession(ctx, &peer{ctx: t.Context()}, 0, plugin.SnapshotSession)
	require.Thatf(t, raw == nil && code == "unavailable", "canceled read: %s, %s", code, raw)
}

func TestPluginSessionBinding(t *testing.T) {
	for _, change := range []string{"cold", "live", "unsubscribe", "revision", "epoch", "client", "transition", "retired", "disconnect"} {
		t.Run(change, func(t *testing.T) {
			s := &Server{ctx: t.Context()}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p := &peer{ctx: ctx}
			h := &handle{s: s, id: "h", file: "private", jobs: make(chan func()), phase: proto.PhaseCold,
				subs: map[*peer]*transcriptWindow{p: {}}, source: "instance"}
			s.handles = map[string]*handle{h.id: h}
			if change != "cold" {
				h.phase, h.client = proto.PhaseLive, new(rpc.Client)
			}
			h.snapshot.Revision = 1
			h.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: h.id, Phase: h.phase, File: h.file, Source: h.source, SelectedRoute: "codex"}
			h.snapshot.Items = []view.Item{{Role: "user", Text: "private"}}
			// Run the actor's two jobs with a deterministic change between
			// capture and the final check. A zero rpc.Client must not be used.
			go func() {
				select {
				case <-s.ctx.Done():
					return
				case capture := <-h.jobs:
					capture()
				}
				switch change {
				case "unsubscribe":
					delete(h.subs, p)
				case "revision":
					h.snapshot.Revision++
				case "epoch":
					h.routes.epoch++
				case "client":
					h.client = new(rpc.Client)
				case "transition":
					h.routes.transition.Store(true)
				case "retired":
					h.retired = true
				case "disconnect":
					cancel()
				}
				select {
				case <-s.ctx.Done():
				case verify := <-h.jobs:
					verify()
				}
			}()
			read := s.pluginReader(p, proto.PluginRunParams{Session: h.id, BindingEpoch: new(uint64)})
			raw, code := read(t.Context(), "demo", plugin.SnapshotSession)
			if change == "cold" || change == "live" {
				var got sessionStats
				require.Thatf(t, code == "" && json.Unmarshal(raw, &got) == nil && got.Driver == "pi" && string(got.Phase) == change && got.Groups["user"].Count == 1, "%s: %s", code, raw)
			} else if raw != nil || code != "unavailable" {
				t.Fatalf("stale read: %s, %s", code, raw)
			}
		})
	}
}

func TestPluginSessionTotalBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _ := pluginContextFixture(t)
		for p := range h.subs {
			// Consume a second before the first capture, then withhold the
			// verification job. It must not receive a fresh 1.5 s budget.
			go func() {
				time.Sleep(time.Second)
				(<-h.jobs)()
			}()
			start := time.Now()
			raw, code := h.pluginSession(t.Context(), p, 0, plugin.SnapshotContext)
			require.That(t, raw == nil && code == "unavailable" && time.Since(start) == 1500*time.Millisecond)
		}
	})
}

func TestPluginSessionCatalogBudget(t *testing.T) {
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

	// Hold the catalog's only connection in a conflicting write. No test
	// access to the store's private connection pool is needed.
	db, err := sql.Open("sqlite", filepath.Join(root, "sessions", "index.sqlite")+"?_txlock=immediate")
	require.NoError(t, err)
	defer db.Close()
	tx, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer tx.Rollback()
	written := make(chan error, 1)
	go func() { written <- index.Rename(t.Context(), h.logicalID, "test") }()
	for {
		probe, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		_, err := index.Members(probe, h.logicalID)
		cancel()
		if errors.Is(err, context.DeadlineExceeded) {
			break
		}
		require.NoError(t, err)
		select {
		case err := <-written:
			t.Fatalf("expected a blocked catalog write, got %v", err)
		default:
		}
	}
	for _, source := range []plugin.SnapshotSource{plugin.SnapshotContext, plugin.SnapshotSession, plugin.SnapshotExtension} {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		raw, code := read(ctx, "demo", source)
		require.That(t, raw == nil && code == "unavailable" && ctx.Err() == context.DeadlineExceeded, source, code)
		cancel()
		select {
		case h.jobs <- func() {}:
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("source %v still occupied the actor after its deadline", source)
		}
	}
	require.NoError(t, tx.Rollback())
	require.NoError(t, <-written)
}
