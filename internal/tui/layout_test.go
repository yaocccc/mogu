package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func TestLayoutNeverOverflows(t *testing.T) {
	m, d := modelFixture(t)
	sizes := [][2]int{{1, 1}, {4, 3}, {20, 7}, {40, 12}, {80, 24}, {140, 40}}
	checkSizes := func() {
		t.Helper()
		for _, s := range sizes {
			checkGeometry(t, m, s[0], s[1])
		}
	}
	checkSizes() // no session at all
	focusLive(t, m, d, "a")
	m.recent = []proto.SessionSummary{{File: "/s/x.jsonl", Name: "一个很长很长很长很长很长的会话标题，带有中文和 emoji 🚀", Modified: time.Now().UnixMilli()}}
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.Statuses = map[string]string{"ext": "ACTIVE\x1b[31m red"}
		meta.Widgets = []proto.Widget{{Key: "w", Lines: []string{"Widget content", "two", "three", "four"}}}
		meta.PendingOperations = []proto.OperationStatus{{OperationID: "run", State: "accepted"}}
		meta.Working = view.Working{Active: true, Present: true, Started: time.Now().Add(-75 * time.Second), Turn: 3, Input: 12000, Output: 3400}
	})
	mustContain(t, m, "ACTIVE", "Widget content", "3 turns", "↑12k")
	mustNotContain(t, m, "\x1b[31m")
	checkSizes()
	typeText(t, m, "/")
	checkSizes()
	m.cur.editor.SetValue("")
	m.cur.comp = completion{}
	withDialogs(t, m, "a", proto.Dialog{ID: "s", Method: "select", Title: "A very long dialog title that will not fit anywhere at all", Message: "Line\nline\nline\nline", Options: []string{"one", "two", "three", "four", "five", "six", "seven", "eight", "nine"}, Created: time.Now().UnixMilli()})
	checkSizes()
	drain(t, m, m.openHelp())
	checkSizes()
	m.modals = nil
	m.sideFocus = true // full-screen sidebar on narrow terminals
	checkSizes()
	m.sideFocus = false
	m.update(wireMsg{gen: m.generation, closed: true})
	checkSizes()
}

func TestSidebarNewSessionOpensDraft(t *testing.T) {
	m, d := modelFixture(t)
	m.update(tea.WindowSizeMsg{Width: 120, Height: 36})
	focusLive(t, m, d, "a")
	screen(m)
	// Clicking the New session row opens a local draft: no request.
	ctx, _ := m.sidebarContext(m.height)
	layout := render.SidebarGeometry(m.height, ctx)
	drain(t, m, m.update(tea.MouseClickMsg{X: 3, Y: layout.NewRow, Button: tea.MouseLeft}))
	noRequest(t, d)
	require.That(t, m.sid() == "" && m.cur.unlisted() && !m.showDashboard(m.cur), "New session did not open a draft")
}

func TestUnknownExtensionLeavesTranscriptAndEditorUnchanged(t *testing.T) {
	m, tb := inspectorFixture(t, 88, 28, view.Item{ID: "a", Role: "assistant", Text: strings.Repeat("history\n\n", 40)})
	tb.follow = true
	tb.editor.SetValue("draft")
	tb.snapshot.Meta.PendingOperations = []proto.OperationStatus{{OperationID: "run", State: "accepted"}}
	before := screen(m)
	body, editor := m.lay.bodyHeight, m.lay.editorTop
	require.That(t, !strings.Contains(before, "排队中") && strings.Contains(before, "draft"))

	tb.snapshot.Meta.Extensions = []proto.ExtensionView{{
		Key: "demo.plan", Renderer: "todos", Revision: 1,
		Data: []byte(`{"steps":[{"id":"a","goal":"extension goal","status":"in_progress"}]}`),
	}}
	require.That(t, screen(m) == before && m.lay.bodyHeight == body && m.lay.editorTop == editor, m.lay)

	for _, action := range m.opts.Keys.Actions() {
		require.That(t, !strings.HasPrefix(action, "mogu.todos."), action)
	}
	for _, k := range keymap {
		require.That(t, !strings.HasPrefix(k.action, "mogu.todos."), k.action)
	}

	// An obsolete user binding must not intercept another action on the same key.
	dir := t.TempDir()
	t.Setenv(proto.EnvStateDir, dir)
	prefs := `{"keybindings":{"mogu.todos.toggle":"alt+s"}}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tui.json"), []byte(prefs), 0600))
	_, keys, err := config.ReadPreferences().Load()
	require.NoError(t, err)
	m.opts.Keys = keys
	press(t, m, key('s', tea.ModAlt))
	require.That(t, m.sideHidden && tb.editor.Value() == "draft")
}

func TestIdleClientDoesNotTick(t *testing.T) {
	m, d := modelFixture(t)
	if ok, _ := m.needsTick(time.Now()); ok {
		t.Fatal("idle client ticks")
	}
	focusLive(t, m, d, "a") // fixture snapshot is busy
	if ok, every := m.needsTick(time.Now()); !ok || every > 200*time.Millisecond {
		t.Fatal("busy session does not animate")
	}
}

func TestSwitchingSessionsKeepsDialogPending(t *testing.T) {
	m, d := modelFixture(t)
	m.acceptLive(nil)
	drain(t, m, event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{{Session: "a"}, {Session: "b"}}}))
	focusLive(t, m, d, "b")
	focusLive(t, m, d, "a")
	withDialogs(t, m, "a", proto.Dialog{ID: "q", Method: "confirm", Title: "Approve?", Created: time.Now().UnixMilli()})
	for _, f := range queued(d) {
		require.That(t, f.Method == proto.MethodSessionsList || f.Method == proto.MethodSessionsDirs, "unexpected request before switching", f.Method)
	}
	press(t, m, key(tea.KeyDown), key(tea.KeyDown, tea.ModCtrl))
	noRequest(t, d) // no answer was sent
	require.That(t, m.sid() == "b" && m.top() == nil && m.cur.ask == nil, "did not switch away from the dialog")
	press(t, m, key(tea.KeyUp, tea.ModCtrl))
	p := m.cur.ask
	require.That(t, m.sid() == "a" && p != nil && p.dialog == "q" && p.selected == 1, "dialog not restored")
}
