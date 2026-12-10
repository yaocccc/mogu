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
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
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

func snapshot(id string) proto.Snapshot {
	return proto.Snapshot{Revision: 3, Meta: proto.SessionMeta{
		SessionInfo: proto.SessionInfo{Session: id, Cwd: "/project", Phase: proto.PhaseLive, Status: proto.StatusWorking, File: "/sessions/" + id + ".jsonl", Title: "Title " + id},
		Busy:        true, Model: view.ModelInfo{ID: "fixture", Provider: "test"}, Thinking: "medium",
	}, Items: []view.Item{{ID: "block", Role: "assistant", Text: "stream"}}}
}

type handler func(f proto.Frame) (any, *proto.Error)

// fakeDaemon speaks only the public WS contract; it never touches files.
type fakeDaemon struct {
	requests chan proto.Frame
	mu       sync.Mutex
	handlers map[string]handler
}

func (d *fakeDaemon) on(method string, h handler) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.handlers[method] = h
}

func (d *fakeDaemon) reply(f proto.Frame) proto.Frame {
	d.mu.Lock()
	h := d.handlers[f.Method]
	d.mu.Unlock()
	var res any = struct{}{}
	var ref proto.SessionRef
	_ = json.Unmarshal(f.Params, &ref)
	switch {
	case h != nil:
		r, e := h(f)
		if e != nil {
			return proto.Frame{ID: f.ID, Error: e}
		}
		res = r
	case f.Method == proto.MethodSessionSubscribe:
		res = snapshot(ref.Session)
	case f.Method == proto.MethodSessionsLive:
		res = proto.SessionsLive{Sessions: []proto.SessionInfo{{Session: "a", Title: "Alpha", File: "/sessions/a.jsonl"}, {Session: "b", Title: "Beta", File: "/sessions/b.jsonl"}}}
	case f.Method == proto.MethodProjectsList:
		res = proto.ProjectsResult{Projects: []proto.Project{{Name: "project", Cwd: "/project", LastUsed: 1}}}
	case f.Method == proto.MethodSessionOpen:
		// Handles are the file's base name: /sessions/a.jsonl -> "a".
		var o proto.SessionOpenParams
		_ = json.Unmarshal(f.Params, &o)
		h := strings.TrimSuffix(o.File[strings.LastIndex(o.File, "/")+1:], ".jsonl")
		res = proto.SessionOpened{Session: proto.SessionInfo{Session: h, File: o.File, Cwd: "/project", Phase: proto.PhaseLive}}
	case f.Method == proto.MethodSessionNew:
		var n proto.SessionNewParams
		_ = json.Unmarshal(f.Params, &n)
		res = proto.SessionOpened{Session: proto.SessionInfo{Session: "n", Cwd: n.Cwd, Phase: proto.PhaseLive}}
	}
	return proto.Frame{ID: f.ID, Result: raw(res)}
}

// newFakeDaemon serves a fakeDaemon on loopback and returns its ws:// address.
func newFakeDaemon(t *testing.T) (*fakeDaemon, string) { return newGuardedDaemon(t, nil) }

// newGuardedDaemon is newFakeDaemon whose upgrades allow decides (HTTP 401
// otherwise); nil allows all.
func newGuardedDaemon(t *testing.T, allow func(*http.Request) bool) (*fakeDaemon, string) {
	t.Helper()
	d := &fakeDaemon{requests: make(chan proto.Frame, 256), handlers: map[string]handler{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if allow != nil && !allow(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		c, e := websocket.Accept(w, r, nil)
		if e != nil {
			return
		}
		defer c.CloseNow()
		for {
			var f proto.Frame
			if wsjson.Read(r.Context(), c, &f) != nil {
				return
			}
			d.requests <- f
			if wsjson.Write(r.Context(), c, d.reply(f)) != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	return d, "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
}

func modelFixture(t *testing.T) (*Model, *fakeDaemon) {
	t.Helper()
	t.Setenv(proto.EnvStateDir, t.TempDir())
	d, address := newFakeDaemon(t)
	life, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	dial := func(ctx context.Context) (*client.Client, proto.DaemonInfo, error) {
		c, e := client.Dial(ctx, address, "mogu_dev_tuiHarnessCredential0001")
		return c, proto.DaemonInfo{PID: 7, StartedAt: 1, Home: "/home/u"}, e
	}
	c, info, e := dial(life)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(c.Close)
	theme, _ := config.LoadTheme(config.DefaultThemeName)
	// Fixtures pin the UI language so assertions do not follow the host locale.
	theme.Language = i18n.Chinese
	m := New(life, c, info, dial, Options{Keys: config.DefaultBindings(), Theme: theme, Cwd: "/project"})
	m.manualPump = true
	m.update(tea.WindowSizeMsg{Width: 100, Height: 30})
	return m, d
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
		case sentMsg:
			pending += v.n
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
			walk(m.receive(msg))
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

// expect returns the next request with method, skipping others.
func expect(t *testing.T, d *fakeDaemon, method string, params any) proto.Frame {
	t.Helper()
	for {
		f := req(t, d)
		if f.Method == method {
			if params != nil {
				if err := json.Unmarshal(f.Params, params); err != nil {
					t.Fatal(err)
				}
			}
			return f
		}
	}
}

func noRequest(t *testing.T, d *fakeDaemon) {
	t.Helper()
	select {
	case f := <-d.requests:
		t.Fatalf("unexpected request %s %s", f.Method, f.Params)
	case <-time.After(30 * time.Millisecond):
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
		if !strings.Contains(s, p) {
			t.Fatalf("screen lacks %q:\n%s", p, s)
		}
	}
}

func mustNotContain(t *testing.T, m *Model, parts ...string) {
	t.Helper()
	s := screen(m)
	for _, p := range parts {
		if strings.Contains(s, p) {
			t.Fatalf("screen unexpectedly has %q:\n%s", p, s)
		}
	}
}

// focusLive opens /sessions/<id>.jsonl in a tab (handle id) or focuses the
// tab already showing it, and applies its snapshot.
func focusLive(t *testing.T, m *Model, d *fakeDaemon, id string) *tab {
	t.Helper()
	if tb := m.byHandle(id); tb != nil {
		drain(t, m, m.activate(tb))
		return tb
	}
	drain(t, m, m.openRecent(recentTarget{file: "/sessions/" + id + ".jsonl", cwd: "/project"}))
	expect(t, d, proto.MethodSessionOpen, nil)
	expect(t, d, proto.MethodSessionSubscribe, nil)
	// A live session loads its slash commands once; consume that request.
	select {
	case f := <-d.requests:
		if f.Method != proto.MethodSessionCommands {
			t.Fatalf("unexpected %s after subscribe", f.Method)
		}
	case <-time.After(20 * time.Millisecond):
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
	if len(rows) != h {
		t.Fatalf("%dx%d: %d rows", w, h, len(rows))
	}
	for i, r := range rows {
		if ansi.StringWidth(r) > w {
			t.Fatalf("%dx%d row %d width %d: %q", w, h, i, ansi.StringWidth(r), r)
		}
	}
}

var _ = fmt.Sprint
