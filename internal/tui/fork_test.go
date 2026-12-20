package tui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

// forkFixture opens session "a" with two finished turns.
func forkFixture(t *testing.T, right bool, lang i18n.Language) (*Model, *fakeDaemon, *tab) {
	t.Helper()
	m, d := wideFixture(t)
	m.opts.SidebarRight = right
	m.setLanguage(lang)
	d.on(proto.MethodSessionSubscribe, func(f proto.Frame) (any, *proto.Error) {
		var ref proto.SessionRef
		_ = json.Unmarshal(f.Params, &ref)
		s := snapshot(ref.Session)
		s.Meta.Busy, s.Meta.Status = false, proto.StatusIdle
		s.Meta.Actions.Fork = true
		s.Items = []view.Item{
			{ID: "u1/0", Role: "user", Text: "first question"},
			{ID: "a1", Role: "assistant", Text: "first answer"},
			{ID: "u2/0", Role: "user", Text: "second question"},
			{ID: "a2", Role: "assistant", Text: "second answer"},
		}
		return s, nil
	})
	tb := focusLive(t, m, d, "a")
	return m, d, tb
}

// userHeader finds the screen cell of the user bubble title holding text
// (the bubble's top border row).
func userHeader(t *testing.T, m *Model, text string) (int, int) {
	t.Helper()
	rows := strings.Split(screen(m), "\n")
	for y, row := range rows {
		if !strings.Contains(row, text) {
			continue
		}
		for h := y - 1; h >= 0; h-- {
			if i := strings.Index(rows[h], "╭"); i >= 0 {
				return ansi.StringWidth(rows[h][:i]) + 2, h
			}
		}
	}
	t.Fatalf("no bubble for %q:\n%s", text, screen(m))
	return 0, 0
}

func TestForkButtonRevealedOnHoverAndClickForks(t *testing.T) {
	for _, lang := range []i18n.Language{i18n.English, i18n.Chinese} {
		bothSides(t, func(t *testing.T, right bool) {
			m, d, src := forkFixture(t, right, lang)
			label := lang.Text("[Fork from here]", "[从此轮fork]")
			mustNotContain(t, m, label)
			x, y := userHeader(t, m, "first question")
			// Hovering the message body (one row below the header) reveals it.
			m.update(tea.MouseMotionMsg{X: x, Y: y + 1})
			id, rect, ok := m.forkTarget(x, y+1)
			require.Thatf(t, ok && id == "u1/0" && rect.y == y && rect.w == ansi.StringWidth(label), "target %q %+v %v", id, rect, ok)
			// Short bubble: the button sits in the empty gutter left of it,
			// inside the main pane.
			if rect.x+rect.w >= x || rect.x < m.lay.mainX {
				t.Fatalf("button %+v not left of the bubble at %d (pane %d)", rect, x, m.lay.mainX)
			}
			row := strings.Split(screen(m), "\n")[y]
			got := ansi.Cut(row, rect.x, rect.x+rect.w)
			require.Thatf(t, got == label, "drawn %q at %d in %q", got, rect.x, row)
			if s := m.pointerShapeAt(rect.x, rect.y); s != pointerHand {
				t.Fatal("pointer", s)
			}
			if s := m.pointerShapeAt(rect.x-1, rect.y); s == pointerHand {
				t.Fatal("hand outside the label")
			}
			// The label is never part of the document (copy stays clean).
			require.That(t, !strings.Contains(ansi.Strip(strings.Join(src.doc.Range(0, src.doc.LineCount()), "\n")), label), "button in the document text")
			// Click forks at once; the request carries the user item ID.
			src.editor.SetValue("my draft")
			src.offset, src.follow = 0, false
			cmd := m.update(tea.MouseClickMsg{X: rect.x, Y: rect.y, Button: tea.MouseLeft})
			require.That(t, src.forking, "not forking")
			mustNotContain(t, m, label) // hidden while the fork is in flight
			d.on(proto.MethodSessionFork, func(proto.Frame) (any, *proto.Error) {
				return proto.SessionForked{File: "/sessions/f.jsonl", NativeID: "nf", Name: "[1]Title a", Cwd: "/project", ParentFile: "/sessions/a.jsonl", Turn: 1}, nil
			})
			d.on(proto.MethodSessionOpen, fixedReply(proto.SessionOpened{Session: proto.SessionInfo{Session: "f", LogicalID: "child", File: "/sessions/f.jsonl", Cwd: "/project"}}, nil))
			drain(t, m, cmd)
			var p proto.SessionForkParams
			expect(t, d, proto.MethodSessionFork, &p)
			require.That(t, p.Session == "a" && p.Entry == "u1/0", p)
			// A new tab opens the fork cold (session.open) and is focused.
			var o proto.SessionOpenParams
			expect(t, d, proto.MethodSessionOpen, &o)
			require.That(t, o.File == "/sessions/f.jsonl", o)
			require.Thatf(t, m.cur != src && m.cur.ready && m.cur.logicalID == "child" && m.cur.file == "/sessions/f.jsonl" && m.cur.editor.Value() == "", "fork tab: %+v", m.cur.file)
			require.That(t, !src.forking && src.editor.Value() == "my draft" && src.offset == 0 && !src.follow && src.session == "a", "source tab changed")
			mustContain(t, m, lang.Text("Forked from turn 1", "已从第 1 轮创建分支"))
		})
	}
}

func TestForkImportsNewFileOnce(t *testing.T) {
	m, d, src := forkFixture(t, false, i18n.English)
	const path = "/sessions/reused.jsonl"
	other := m.addTab(src.cwd)
	other.file, other.logicalID = path, "unrelated"
	d.on(proto.MethodSessionFork, fixedReply(proto.SessionForked{File: path, Turn: 1}, nil))
	child := proto.SessionInfo{Session: "fresh", LogicalID: "child", File: path, Cwd: src.cwd}
	d.on(proto.MethodSessionOpen, fixedReply(proto.SessionOpened{Session: child}, nil))
	d.on(proto.MethodSessionSubscribe, fixedReply(proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: child}}, nil))
	drain(t, m, m.requestFork(src, "u1/0"))
	var first proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &first)
	require.That(t, first.File == path && first.LogicalID == "" && m.cur != other && m.cur.logicalID == "child" && m.cur.ready, first)
	drain(t, m, m.lost(m.cur))
	var reopened proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &reopened)
	require.That(t, reopened.LogicalID == "child" && reopened.File == "" && m.cur.ready, reopened)
}

func TestForkFileOpenFailure(t *testing.T) {
	m, d, src := forkFixture(t, false, i18n.English)
	d.on(proto.MethodSessionSubmit, fixedReply(nil, &proto.Error{Code: proto.CodeUnknown, Message: "outcome unknown"}))
	src.editor.SetValue("original")
	press(t, m, key(tea.KeyEnter))
	var input proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &input)
	src.editor.SetValue("source draft")
	const path = "/sessions/child.jsonl"
	d.on(proto.MethodSessionFork, fixedReply(proto.SessionForked{File: path, Turn: 1}, nil))
	d.on(proto.MethodSessionOpen, fixedReply(nil, &proto.Error{Code: proto.CodeNotFound, Message: "child file missing"}))
	require.That(t, m.requestFork(src, "u1/0")() == nil)
	expect(t, d, proto.MethodSessionFork, nil)
	var open tea.Cmd
	select {
	case reply := <-m.conn.Events():
		open = m.receive(reply)
	case <-time.After(2 * time.Second):
		t.Fatal("no fork response")
	}
	child := m.cur
	require.That(t, child != src && child.opening && !child.draftOnly())
	child.editor.SetValue("child draft")
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	drain(t, m, open)
	var p proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &p)
	require.That(t, p.File == path && p.LogicalID == "", p)
	require.That(t, m.toast.level == levelError && strings.Contains(m.toast.text, "Opening the session failed") && strings.Contains(m.toast.text, "child file missing"), m.toast.text)
	require.That(t, !src.forking && src.session == "a" && src.editor.Value() == "source draft")
	require.That(t, m.cur == child && !child.opening && !child.ready && child.session == "" && child.file == path && !child.draftOnly())
	for _, f := range queued(d) {
		require.That(t, f.Method == proto.MethodSessionsList || f.Method == proto.MethodSessionsDirs, f.Method)
	}
	drain(t, m, m.attachTab(child))
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	require.That(t, !child.draftOnly() && child.editor.Value() == "child draft")
	// A late receipt must still restore only the source's unsent input.
	drain(t, m, event(m, proto.EventSessionOperationChanged, proto.OperationStatus{LogicalID: "a", OperationID: input.OperationID, State: "cancelled"}))
	require.That(t, src.editor.Value() == "original\n\nsource draft" && child.editor.Value() == "child draft" && m.cur == child)
}

func TestForkButtonHiddenWhereCovered(t *testing.T) {
	m, _, src := forkFixture(t, false, i18n.Chinese)
	x, y := userHeader(t, m, "first question")
	visible := func() bool {
		m.update(tea.MouseMotionMsg{X: x, Y: y + 1})
		_, _, ok := m.forkTarget(x, y+1)
		return ok
	}
	require.That(t, visible(), "not shown")
	// Assistant messages have no button.
	ax, ay := userHeader(t, m, "first answer")
	if _, _, ok := m.forkTarget(ax, ay+1); ok {
		t.Fatal("button on an assistant message")
	}
	// A popup owns the screen.
	drain(t, m, m.openHelp())
	require.That(t, !visible(), "shown under a popup")
	press(t, m, key(tea.KeyEscape))
	// The sidebar has focus.
	m.sideFocus = true
	require.That(t, !visible(), "shown while the sidebar has focus")
	m.sideFocus = false
	// Too low a terminal.
	m.update(tea.WindowSizeMsg{Width: 120, Height: 7})
	if _, _, ok := m.forkTarget(x, y+1); ok {
		t.Fatal("shown below 8 rows")
	}
	m.update(tea.WindowSizeMsg{Width: 120, Height: 36})
	// Under a toast (laid over the hovered cell).
	require.That(t, visible(), "not shown after resizing back")
	m.lay.toast = popupGeom{x: x - m.lay.mainX - 1, y: y + 1, w: 4, h: 1, active: true}
	if _, _, ok := m.forkTarget(x, y+1); ok {
		t.Fatal("shown under the toast")
	}
	m.lay.toast = popupGeom{}
	// A pending fork hides it.
	src.forking = true
	require.That(t, !visible(), "shown while forking")
	src.forking = false
	// A draft tab has nothing to fork.
	drain(t, m, m.newDraft())
	if _, _, ok := m.forkTarget(x, y+1); ok {
		t.Fatal("shown on a draft")
	}
}

func TestForkStaleAndRefusedReplies(t *testing.T) {
	m, d, src := forkFixture(t, false, i18n.Chinese)
	x, y := userHeader(t, m, "first question")
	m.update(tea.MouseMotionMsg{X: x, Y: y + 1})
	_, rect, _ := m.forkTarget(x, y+1)
	tabs := len(m.tabs)
	// A late reply for an older request is dropped.
	cmd := m.update(tea.MouseClickMsg{X: rect.x, Y: rect.y, Button: tea.MouseLeft})
	src.forkVersion++ // as if the tab had sent again since
	d.on(proto.MethodSessionFork, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionForked{File: "/sessions/late.jsonl", Turn: 1}, nil
	})
	drain(t, m, cmd)
	expect(t, d, proto.MethodSessionFork, nil)
	noRequest(t, d)
	require.That(t, len(m.tabs) == tabs && firstMatch(m.tabs, func(t *tab) bool { return sameFile(t.file, "/sessions/late.jsonl") }) == nil, "stale reply opened a tab")
	src.forking = false

	cases := []struct {
		err *proto.Error
		en  string
		zh  string
	}{
		{&proto.Error{Code: proto.CodeUnavailable, Reason: "delivery_unknown"}, "history list", "查看历史列表"},
		{&proto.Error{Code: proto.CodeUnavailable, Reason: "unsupported_fork"}, "unavailable", "不支持分叉"},
		{&proto.Error{Code: proto.CodeUnavailable, Reason: proto.ForkBusyTurn}, "still running", "仍在运行"},
		{&proto.Error{Code: proto.CodeUnavailable, Reason: proto.ForkIncompleteReply}, "did not finish", "回复未完成"},
		{&proto.Error{Code: proto.CodeUnavailable, Reason: proto.ForkChanged}, "choose the turn again", "重新选择"},
		{&proto.Error{Code: proto.CodeUnavailable, Reason: proto.ForkNoTurn}, "not in the current conversation", "找不到该轮"},
		{&proto.Error{Code: proto.CodeUnavailable, Reason: proto.ForkFailed, Message: "disk full"}, "disk full", "disk full"},
		{&proto.Error{Code: proto.CodeReadOnly, Message: "pi 42"}, "read-only", "只读"},
		{&proto.Error{Code: proto.CodeBackend, Message: "failed to fork"}, "Fork failed (backend): failed to fork", "创建分支失败（backend）：failed to fork"},
		{&proto.Error{Code: proto.CodeUnknown, Message: "timeout"}, "not retried", "未自动重试"},
		{&proto.Error{Code: proto.CodeUnavailable, Reason: "logical_session_required", Message: "logical session unavailable: logical_session_required"}, "reopen it from the history list", "重新打开会话后再试"},
		{&proto.Error{Code: proto.CodeUnavailable, Reason: "binding_changed", Message: "logical session unavailable: binding_changed"}, "binding changed", "绑定的后端已变化"},
		{&proto.Error{Code: proto.CodeUnavailable, Reason: "identity_pending", Message: "logical session unavailable: identity_pending"}, "not saved yet", "尚未保存"},
		{&proto.Error{Code: proto.CodeUnavailable, Reason: "read_only", Message: "logical session unavailable: read_only"}, "read-only here", "只读"},
		// not_found must not drop or reopen the tab.
		{&proto.Error{Code: proto.CodeNotFound, Message: "gone"}, "Fork failed", "创建分支失败"},
	}
	for _, lang := range []i18n.Language{i18n.English, i18n.Chinese} {
		m.setLanguage(lang)
		for _, c := range cases {
			d.on(proto.MethodSessionFork, func(proto.Frame) (any, *proto.Error) { return nil, c.err })
			m.toast = toast{}
			drain(t, m, m.requestFork(src, "u1/0"))
			expect(t, d, proto.MethodSessionFork, nil)
			noRequest(t, d)
			require.Thatf(t, !src.forking && src.session == "a" && m.cur == src && len(m.tabs) == tabs, "%v: source tab disturbed", c.err)
			want := lang.Text(c.en, c.zh)
			require.Thatf(t, strings.Contains(m.toast.text, want), "%s %v: toast %q lacks %q", lang, c.err, m.toast.text, want)
			require.Thatf(t, !(strings.Contains(m.toast.text, "logical session")), "%s %v: toast leaks daemon detail %q", lang, c.err, m.toast.text)
		}
	}
}

func TestForkLocalRefusals(t *testing.T) {
	m, d, src := forkFixture(t, false, i18n.English)
	// The running turn is refused locally without a request.
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.Busy = true })
	drain(t, m, m.requestFork(src, "u2/0"))
	noRequest(t, d)
	require.That(t, !(src.forking) && strings.Contains(m.toast.text, "still running"), m.toast.text)
	// Disconnecting forgets an in-flight fork and says the result is unknown.
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.Busy = false })
	src.forking = true
	m.disconnected()
	require.That(t, !(src.forking) && strings.Contains(m.toast.text, "fork result is unknown"), m.toast.text)
}

func TestLogicalForkOpensChild(t *testing.T) {
	m, d, src := forkFixture(t, false, i18n.English)
	src.file, src.logicalID = "", "parent"
	src.snapshot.Meta.File, src.snapshot.Meta.LogicalID = "", "parent"
	src.snapshot.Meta.NativeID = "native-parent"
	src.snapshot.Meta.SelectedRoute = "next"
	src.snapshot.Meta.ActiveRoute = "original"
	d.on(proto.MethodSessionFork, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionForked{LogicalID: "child", ParentLogicalID: "parent", NativeID: "native-child", Cwd: "/project", Turn: 2}, nil
	})
	child := proto.SessionInfo{Session: "b", LogicalID: "child", ParentLogicalID: "parent", Cwd: "/project"}
	d.on(proto.MethodSessionOpen, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionOpened{Session: child}, nil
	})
	d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) {
		return proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: child}}, nil
	})
	typeText(t, m, "/fork")
	press(t, m, key(tea.KeyEnter))
	src.editor.SetValue("keep draft")
	press(t, m, key(tea.KeyEnter))
	var fp proto.SessionForkParams
	expect(t, d, proto.MethodSessionFork, &fp)
	require.That(t, fp.Entry == "u2/0" && fp.Session == "a", fp)
	var op proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &op)
	require.That(t, op.LogicalID == "child" && op.File == "" && m.cur.logicalID == "child" && m.cur.session == "b", op)
	require.That(t, !src.forking && src.logicalID == "parent" && src.editor.Value() == "keep draft" && src.meta().SelectedRoute == "next", "changed source")
}

func TestLogicalForkMouseDeliveryUnknown(t *testing.T) {
	m, d, src := forkFixture(t, false, i18n.English)
	src.file, src.logicalID = "", "parent"
	src.snapshot.Meta.File, src.snapshot.Meta.LogicalID = "", "parent"
	d.on(proto.MethodSessionFork, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "delivery_unknown"}
	})
	x, y := userHeader(t, m, "first question")
	m.update(tea.MouseMotionMsg{X: x, Y: y + 1})
	_, rect, ok := m.forkTarget(x, y+1)
	require.That(t, ok, "missing logical fork button")
	drain(t, m, m.update(tea.MouseClickMsg{X: rect.x, Y: rect.y, Button: tea.MouseLeft}))
	var fp proto.SessionForkParams
	expect(t, d, proto.MethodSessionFork, &fp)
	require.That(t, fp.Entry == "u1/0" && m.cur == src && !src.forking && strings.Contains(m.toast.text, "history list"), fp)
	noRequest(t, d)
}

func TestLogicalForkRejectsUnexpectedTarget(t *testing.T) {
	m, d, src := forkFixture(t, false, i18n.English)
	src.file, src.logicalID = "", "parent"
	src.snapshot.Meta.File, src.snapshot.Meta.LogicalID = "", "parent"
	r := request{tab: src.id, logicalID: "parent", session: src.session}
	for _, v := range []proto.SessionForked{
		{LogicalID: "other", ParentLogicalID: "wrong", NativeID: "x", Turn: 1, Cwd: "/project"},
		{LogicalID: "parent", ParentLogicalID: "parent", NativeID: "x", Turn: 1, Cwd: "/project"},
		{File: "/wrong.jsonl"},
	} {
		src.forking = true
		drain(t, m, m.forkReady(r, v))
		require.That(t, !src.forking && m.cur == src && strings.Contains(m.toast.text, "history list"), v)
	}
	src.forking, src.logicalID = true, "rebound"
	drain(t, m, m.forkReady(r, proto.SessionForked{LogicalID: "child", ParentLogicalID: "parent", NativeID: "x", Turn: 1, Cwd: "/project"}))
	require.That(t, m.cur == src && !src.forking, "opened a stale fork")
	noRequest(t, d)
}

func TestForkCommandListsTurns(t *testing.T) {
	m, d, src := forkFixture(t, false, i18n.Chinese)
	typeText(t, m, "/fork")
	press(t, m, key(tea.KeyEnter))
	p := m.top()
	require.Thatf(t, p != nil && p.tag == "fork" && len(p.options) == 2, "popup %+v", p)
	require.Thatf(t, p.options[0].label == "第 2 轮 · second question" && p.options[0].detail == "回复：second answer" && p.options[1].value == "u1/0", "%+v", p.options)
	mustContain(t, m, "从某一轮分叉", "第 1 轮 · first question")
	d.on(proto.MethodSessionFork, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionForked{File: "/sessions/f2.jsonl", Cwd: "/project", Turn: 2}, nil
	})
	child := proto.SessionInfo{Session: "f2", LogicalID: "child", File: "/sessions/f2.jsonl", Cwd: "/project", Phase: proto.PhaseCold}
	d.on(proto.MethodSessionOpen, fixedReply(proto.SessionOpened{Session: child}, nil))
	d.on(proto.MethodSessionSubscribe, fixedReply(proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: child}}, nil))
	press(t, m, key(tea.KeyEnter))
	var fp proto.SessionForkParams
	expect(t, d, proto.MethodSessionFork, &fp)
	require.That(t, fp.Entry == "u2/0", fp)
	var open proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &open)
	require.That(t, open.File == child.File && open.LogicalID == "", open)
	var sub proto.SessionRef
	expect(t, d, proto.MethodSessionSubscribe, &sub)
	require.That(t, sub.Session == child.Session && m.cur != src && m.cur.ready && m.cur.session == child.Session && m.cur.logicalID == child.LogicalID && m.cur.file == child.File && !src.forking, m.cur.file)
	// A draft says why instead of listing.
	drain(t, m, m.newDraft())
	typeText(t, m, "/fork")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top() == nil && strings.Contains(m.toast.text, "草稿无法分叉"), m.toast.text)
	// app.session.fork is unbound by default.
	require.That(t, len(m.opts.Keys.Keys("app.session.fork")) == 0, "bound by default")
}
