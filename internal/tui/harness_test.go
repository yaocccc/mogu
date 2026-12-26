package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/secure/securetest"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

func raw(v any) json.RawMessage {
	b, e := json.Marshal(v)
	if e != nil {
		panic(e)
	}
	return b
}

func itoa(n int) string { return fmt.Sprint(n) }

func (m *Model) needsTick(now time.Time) (bool, time.Duration) {
	_, every := m.nextTick(now)
	return every > 0, every
}

func snapshot(id string) proto.Snapshot {
	return proto.Snapshot{Revision: 3, Meta: proto.SessionMeta{
		SessionInfo: proto.SessionInfo{Session: id, Cwd: "/project", Phase: proto.PhaseLive, Status: proto.StatusWorking, File: "/sessions/" + id + ".jsonl", Title: "Title " + id, Source: "pi", ActiveRoute: "fixture", ActiveThinking: "medium"},
		Busy:        true, Model: view.ModelInfo{ID: "fixture", Provider: "test"}, Thinking: "medium",
	}, Items: []view.Item{{ID: "block", Role: "assistant", Text: "stream"}}}
}

type handler func(f proto.Frame) (any, *proto.Error)

// fakeDaemon speaks only the public WS contract; it never touches files.
type fakeDaemon struct {
	requests chan proto.Frame
	mu       sync.Mutex
	handlers map[string]handler
	opened   map[string]proto.SessionInfo
}

func (d *fakeDaemon) on(method string, h handler) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.handlers[method] = h
}

func (d *fakeDaemon) reply(f proto.Frame) proto.Frame {
	var ref proto.SessionRef
	_ = json.Unmarshal(f.Params, &ref)
	d.mu.Lock()
	h, info := d.handlers[f.Method], d.opened[ref.Session]
	d.mu.Unlock()
	var res any = struct{}{}
	switch {
	case h != nil:
		r, e := h(f)
		if e != nil {
			return proto.Frame{ID: f.ID, Error: e}
		}
		res = r
	case f.Method == proto.MethodSessionSubscribe:
		s := snapshot(ref.Session)
		// Only the daemon's explicit open/create result supplies an identity.
		s.Meta.LogicalID = info.LogicalID
		if info.Phase == proto.PhaseCold {
			s.Meta.SessionInfo = info
			s.Meta.Busy = false
		}
		res = s
	case f.Method == proto.MethodSessionSubmit:
		p, _ := decode[proto.SubmitParams](f.Params)
		res = proto.OperationStatus{OperationID: p.OperationID, LogicalID: info.LogicalID, RouteID: p.RouteID, State: "completed"}
	case f.Method == proto.MethodSessionModels:
		res = proto.ModelsResult{Routes: []proto.ModelRoute{fixtureRoute()}}
	case f.Method == proto.MethodSessionsLive:
		res = proto.SessionsLive{Sessions: []proto.SessionInfo{{Session: "a", LogicalID: "a", Title: "Alpha", File: "/sessions/a.jsonl"}, {Session: "b", LogicalID: "b", Title: "Beta", File: "/sessions/b.jsonl"}}}
	case f.Method == proto.MethodProjectsList:
		res = proto.ProjectsResult{Projects: []proto.Project{{Name: "project", Cwd: "/project", LastUsed: 1}}}
	case f.Method == proto.MethodSessionOpen:
		// This fixture uses the logical ID as the temporary handle.
		var o proto.SessionOpenParams
		_ = json.Unmarshal(f.Params, &o)
		h := o.LogicalID
		if h == "" || o.File != "" {
			return proto.Frame{ID: f.ID, Error: &proto.Error{Code: proto.CodeBadRequest, Message: "expected logical ID only"}}
		}
		res = proto.SessionOpened{Session: proto.SessionInfo{Session: h, LogicalID: h, Cwd: "/project", Phase: proto.PhaseLive}}
	case f.Method == proto.MethodSessionNew:
		var n proto.SessionNewParams
		_ = json.Unmarshal(f.Params, &n)
		res = proto.SessionOpened{Session: proto.SessionInfo{Session: "n", LogicalID: "n", Source: "pi", Cwd: n.Cwd, Phase: proto.PhaseCold}}
	}
	if v, ok := res.(proto.SessionOpened); ok {
		d.mu.Lock()
		d.opened[v.Session.Session] = v.Session
		d.mu.Unlock()
	}
	return proto.Frame{ID: f.ID, Result: raw(res)}
}

const (
	harnessCredential = "mogu_dev_tuiHarnessCredential0001"
	pipeDaemonAddress = "ws://127.0.0.1:18765/ws"
)

// newPipeDaemon serves a fakeDaemon over in-memory client.Pipe connections
// without TCP sockets, HTTP upgrades, or Noise handshakes.
func newPipeDaemon(t *testing.T) (*fakeDaemon, Dialer) {
	t.Helper()
	d := &fakeDaemon{requests: make(chan proto.Frame, 256), handlers: map[string]handler{}, opened: map[string]proto.SessionInfo{}}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var pipes []*client.Pipe
	t.Cleanup(func() {
		mu.Lock()
		ps := pipes
		pipes = nil
		mu.Unlock()
		for _, p := range ps {
			_ = p.Close()
		}
		wg.Wait()
	})
	dial := func(ctx context.Context) (*client.Client, proto.DaemonInfo, error) {
		if err := ctx.Err(); err != nil {
			return nil, proto.DaemonInfo{}, err
		}
		c, p := client.NewPipe(pipeDaemonAddress)
		mu.Lock()
		pipes = append(pipes, p)
		mu.Unlock()
		wg.Go(func() {
			defer p.Close()
			for {
				f, err := p.ReadFrame(context.Background())
				if err != nil {
					return
				}
				d.requests <- f
				if p.WriteFrame(context.Background(), d.reply(f)) != nil {
					return
				}
			}
		})
		return c, proto.DaemonInfo{PID: 7, StartedAt: 1, Home: "/home/u"}, nil
	}
	return d, dial
}

// newFakeDaemon serves a fakeDaemon on loopback and returns its ws:// address.
func newFakeDaemon(t *testing.T) (*fakeDaemon, string) {
	return newGuardedDaemon(t, harnessCredential, switchCredential, localSwitchCredential, testCredential)
}

// newGuardedDaemon accepts only the paired devices in credentials.
func newGuardedDaemon(t *testing.T, credentials ...string) (*fakeDaemon, string) {
	t.Helper()
	d := &fakeDaemon{requests: make(chan proto.Frame, 256), handlers: map[string]handler{}, opened: map[string]proto.SessionInfo{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := securetest.Accept(w, r, credentials...)
		if e != nil {
			return
		}
		defer c.CloseNow()
		for {
			var f proto.Frame
			if securetest.Read(r.Context(), c, &f) != nil {
				return
			}
			d.requests <- f
			if securetest.Write(r.Context(), c, d.reply(f)) != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	return d, "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
}

func fixtureRoute() proto.ModelRoute {
	return proto.ModelRoute{RouteID: "fixture", BackendID: "pi", Model: "fixture", Provider: "test", Available: true, Images: true, Thinking: []string{"low", "medium", "high"}}
}

func seedDraft(m *Model) {
	m.previews[m.opts.Cwd] = &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{fixtureRoute()}}
}

func newModelFixture(t *testing.T, d *fakeDaemon, dial Dialer) (*Model, *fakeDaemon) {
	t.Helper()
	life, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	c, info, e := dial(life)
	require.NoError(t, e)
	t.Cleanup(c.Close)
	theme, _ := config.LoadTheme(config.DefaultThemeName)
	// Fixtures pin the UI language so assertions do not follow the host locale.
	theme.Language = i18n.Chinese
	m := New(life, c, info, dial, Options{Keys: config.DefaultBindings(), Theme: theme, Cwd: "/project", StateDir: t.TempDir()})
	m.manualPump = true
	m.noTickDelay = true
	m.update(tea.WindowSizeMsg{Width: 100, Height: 30})
	return m, d
}

func modelFixture(t *testing.T) (*Model, *fakeDaemon) {
	t.Helper()
	d, dial := newPipeDaemon(t)
	return newModelFixture(t, d, dial)
}

func netModelFixture(t *testing.T) (*Model, *fakeDaemon) {
	t.Helper()
	d, address := newFakeDaemon(t)
	dial := func(ctx context.Context) (*client.Client, proto.DaemonInfo, error) {
		c, e := client.Dial(ctx, address, harnessCredential)
		return c, proto.DaemonInfo{PID: 7, StartedAt: 1, Home: "/home/u"}, e
	}
	return newModelFixture(t, d, dial)
}

// drain runs cmd, feeds every daemon response back in wire order, and
// follows up returned commands. Timers (debounce) are delivered too.
func drain(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	pending := 0
	var walk func(tea.Cmd)
	walk = func(c tea.Cmd) {
		if c == nil {
			return
		}
		switch v := c().(type) {
		case nil:
			pending++
		case tea.BatchMsg:
			for _, x := range v {
				walk(x)
			}
		case localFailure:
			t.Fatalf("request failed: %v", v.err)
		case tea.QuitMsg:
		default:
			walk(m.update(v))
		}
	}
	walk(cmd)
	for pending > 0 {
		pending--
		select {
		case msg := <-m.conn.Events():
			walk(tea.Batch(m.receive(msg), m.ensureFooter(), m.ensureSummary()))
		case <-time.After(2 * time.Second):
			t.Fatal("no response")
		}
	}
}

// req returns the next request the daemon saw, skipping nothing.
func req(t *testing.T, d *fakeDaemon) proto.Frame {
	t.Helper()
	select {
	case f := <-d.requests:
		return f
	case <-time.After(2 * time.Second):
		t.Fatal("no request")
	}
	return proto.Frame{}
}

// queued returns pending requests in arrival order without waiting.
// The result is conclusive only after drain or press, with no background sender.
func queued(d *fakeDaemon) []proto.Frame {
	var frames []proto.Frame
	for {
		select {
		case f := <-d.requests:
			frames = append(frames, f)
		default:
			return frames
		}
	}
}

// expect returns the next request with method, skipping others.
func expect(t *testing.T, d *fakeDaemon, method string, params any) proto.Frame {
	t.Helper()
	for {
		f := req(t, d)
		if f.Method == method {
			if params != nil {
				require.NoError(t, json.Unmarshal(f.Params, params))
			}
			return f
		}
	}
}

// noQueuedRequest is for synchronous commands after drain (or press).
// The daemon queues each request before sending the reply that unblocks seq.
// With no background sender, an empty queue is conclusive.
func noQueuedRequest(t *testing.T, d *fakeDaemon) {
	t.Helper()
	select {
	case f := <-d.requests:
		t.Fatalf("unexpected request %s %s", f.Method, f.Params)
	default:
	}
}

func event(m *Model, name string, data any) tea.Cmd {
	return m.receive(client.Message{Frame: proto.Frame{Event: name, Data: raw(data)}})
}

func key(code rune, mod ...tea.KeyMod) tea.KeyPressMsg {
	k := tea.KeyPressMsg{Code: code}
	for _, x := range mod {
		k.Mod |= x
	}
	if mod == nil && code >= 32 && code < tea.KeyExtended {
		k.Text = string(code)
	}
	return k
}

func press(t *testing.T, m *Model, keys ...tea.KeyPressMsg) {
	t.Helper()
	for _, k := range keys {
		drain(t, m, m.update(k))
	}
}

func typeText(t *testing.T, m *Model, s string) {
	t.Helper()
	for _, r := range s {
		press(t, m, key(r))
	}
}

func screen(m *Model) string { return ansi.Strip(m.View().Content) }

func mustContain(t *testing.T, m *Model, parts ...string) {
	t.Helper()
	s := screen(m)
	for _, p := range parts {
		require.Thatf(t, strings.Contains(s, p), "screen lacks %q:\n%s", p, s)
	}
}

func mustNotContain(t *testing.T, m *Model, parts ...string) {
	t.Helper()
	s := screen(m)
	for _, p := range parts {
		require.Thatf(t, !strings.Contains(s, p), "screen unexpectedly has %q:\n%s", p, s)
	}
}

// focusLive opens a logical session (fixture handle id) or focuses the
// tab already showing it, and applies its snapshot.
func focusLive(t *testing.T, m *Model, d *fakeDaemon, id string) *tab {
	t.Helper()
	if tb := m.byHandle(id); tb != nil {
		drain(t, m, m.activate(tb))
		return tb
	}
	// Leave earlier requests for the caller. Never skip writes looking for
	// the expected open/subscribe pair.
	prior := queued(d)
	drain(t, m, m.openRecent(recentTarget{logicalID: id, file: "/sessions/" + id + ".jsonl", cwd: "/project"}))
	f := req(t, d)
	open, err := decode[proto.SessionOpenParams](f.Params)
	require.NoError(t, err)
	require.That(t, f.Method == proto.MethodSessionOpen && open.LogicalID == id && open.File == "", f.Method, open)
	sub := req(t, d)
	ref, err := decode[proto.SessionRef](sub.Params)
	require.NoError(t, err)
	require.That(t, sub.Method == proto.MethodSessionSubscribe && ref.Session == id && ref.MaxBytes > 0 && ref.ToolDisplay, sub.Method, ref)
	// Validate all follow-up reads. No write may be hidden by fixture setup.
	for _, f := range queued(d) {
		require.Thatf(t, f.Method == proto.MethodSessionCommands || f.Method == proto.MethodSessionModels || f.Method == proto.MethodModelsPreview, "unexpected %s after subscribe", f.Method)
	}
	for _, f := range prior {
		d.requests <- f
	}
	return m.byHandle(id)
}

// focusTab focuses the tab bound to handle id.
func focusTab(m *Model, id string) tea.Cmd { return m.activate(m.byHandle(id)) }

// patchMeta applies a full-meta patch to a ready tab.
func patchMeta(t *testing.T, m *Model, id string, edit func(*proto.SessionMeta)) {
	t.Helper()
	tb := m.byHandle(id)
	meta := tb.snapshot.Meta
	edit(&meta)
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: id, Revision: tb.snapshot.Revision + 1, Meta: &meta}))
}

func checkGeometry(t *testing.T, m *Model, w, h int) {
	t.Helper()
	m.update(tea.WindowSizeMsg{Width: w, Height: h})
	rows := strings.Split(screen(m), "\n")
	require.Thatf(t, len(rows) == h, "%dx%d: %d rows", w, h, len(rows))
	for i, r := range rows {
		if ansi.StringWidth(r) > w {
			t.Fatalf("%dx%d row %d width %d: %q", w, h, i, ansi.StringWidth(r), r)
		}
	}
}

var _ = fmt.Sprint
