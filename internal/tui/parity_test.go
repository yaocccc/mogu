package tui

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// Tests for the pi-goui look: sidebar geometry and targets, pointer shapes,
// the editor footer, branch lookup and the daemon clock offset.

func wideFixture(t *testing.T) (*Model, *fakeDaemon) {
	m, d := modelFixture(t)
	m.update(tea.WindowSizeMsg{Width: 120, Height: 36})
	return m, d
}

// wideSideFixture is a wide model with the sidebar on the given side, focused on live session "a".
func wideSideFixture(t *testing.T, right bool) (*Model, *fakeDaemon, *tab) {
	m, d := wideFixture(t)
	m.opts.SidebarRight = right
	return m, d, focusLive(t, m, d, "a")
}

// bothSides runs a sidebar test with the sidebar on the left (default) and
// on the right.
func bothSides(t *testing.T, test func(t *testing.T, right bool)) {
	for _, right := range []bool{false, true} {
		name := render.Variant(right, "right", "left")
		t.Run(name, func(t *testing.T) { test(t, right) })
	}
}

func sideLayout(m *Model) (render.SidebarContext, render.SidebarLayout) {
	screen(m) // lay out the frame first
	ctx, _ := m.sidebarContext(m.height)
	return ctx, render.SidebarGeometry(m.height, ctx)
}

func TestSidebarIsOnTheLeftByDefaultAndRightOnRequest(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	rows := strings.Split(screen(m), "\n")
	if c := strings.Index(rows[0], "project"); c < 0 || ansi.StringWidth(rows[0][:c]) > 2 {
		t.Fatalf("project header not in a left sidebar: %q", rows[0])
	}
	last := rows[len(rows)-1]
	require.Thatf(t, strings.HasSuffix(strings.TrimRight(ansi.Strip(last), " "), "┘"), "editor frame not at the right edge: %q", last)
	m.opts.SidebarRight = true
	rows = strings.Split(screen(m), "\n")
	if c := strings.Index(rows[0], "project"); c < 0 || ansi.StringWidth(rows[0][:c]) < 90 {
		t.Fatalf("project header not in a right sidebar: %q", rows[0])
	}
	require.Thatf(t, strings.Contains(rows[len(rows)-1], "┘") && strings.Index(rows[len(rows)-1], "└") == 0, "editor frame not at the left edge: %q", rows[len(rows)-1])
}

func TestSidebarTargets(t *testing.T) { bothSides(t, testSidebarTargets) }

func testSidebarTargets(t *testing.T, right bool) {
	m, d := wideFixture(t)
	m.acceptLive(nil) // These sessions are started after connecting.
	m.opts.SidebarRight = right
	focusLive(t, m, d, "a")
	drain(t, m, event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{
		{Session: "a", LogicalID: "a", Title: "Alpha", File: "/sessions/a.jsonl", Cwd: "/project", Status: proto.StatusIdle, Phase: proto.PhaseLive},
		{Session: "b", LogicalID: "b", Title: "Beta", File: "/sessions/b.jsonl", Cwd: "/project", Status: proto.StatusIdle, Phase: proto.PhaseLive},
	}}))
	now := time.Now()
	m.recent = []proto.SessionSummary{
		{LogicalID: "old", File: "/sessions/old.jsonl", Name: "Old talk", Cwd: "/project", Modified: now.Add(-3 * time.Hour).UnixMilli()},
		{LogicalID: "child", ParentLogicalID: "old", File: "/sessions/child.jsonl", Name: "Child talk", ParentFile: "/sessions/old.jsonl", Cwd: "/project", Modified: now.Add(-time.Hour).UnixMilli()},
		{LogicalID: "b", File: "/sessions/b.jsonl", Name: "Beta", Cwd: "/project", Modified: now.UnixMilli()},
	}
	_, layout := sideLayout(m)
	x := m.sideX() + 3
	rows := strings.Split(screen(m), "\n")
	// Threaded RECENTS: newest family first, the child indented under its parent.
	want := []string{"Beta", "Old talk", "↳ Child talk"}
	for i, w := range want {
		require.Thatf(t, strings.Contains(rows[layout.HistoryStart+i], w), "history row %d = %q, want %q", i, rows[layout.HistoryStart+i], w)
	}
	// Hovering a history row shows its tooltip; the row gets the card background.
	m.update(tea.MouseMotionMsg{X: x, Y: layout.HistoryStart + 1})
	require.That(t, strings.Contains(m.View().Content, "\x1b[48;2;57;64;66m"), "hovered history row not highlighted")
	mustContain(t, m, time.UnixMilli(m.recent[0].Modified).Local().Format("2006-01-02 15:04"))
	// Clicking a closed history row opens it; an open one focuses its handle.
	drain(t, m, m.update(tea.MouseClickMsg{X: x, Y: layout.HistoryStart + 1, Button: tea.MouseLeft}))
	var open proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &open)
	require.That(t, open.LogicalID == "old" && open.File == "", open)
	expect(t, d, proto.MethodSessionSubscribe, nil)
	// A running session with a file opens the same (shared) handle.
	drain(t, m, m.update(tea.MouseClickMsg{X: x, Y: layout.HistoryStart, Button: tea.MouseLeft}))
	expect(t, d, proto.MethodSessionOpen, &open)
	require.Thatf(t, m.sid() == "b" && open.LogicalID == "b" && open.File == "", "running history row did not attach to its handle: %q", m.sid())
	expect(t, d, proto.MethodSessionSubscribe, nil)
	// Clicking it again focuses the existing tab.
	drain(t, m, focusTab(m, "a"))
	drain(t, m, m.update(tea.MouseClickMsg{X: x, Y: layout.HistoryStart, Button: tea.MouseLeft}))
	require.That(t, m.sid() == "b" && len(m.tabs) == 3, "second open added a tab")
	// Cards are this client's tabs: clicking focuses; hovering reveals 关闭
	// and clicking it closes the tab (unsubscribe, never session.close).
	_, layout = sideLayout(m)
	drain(t, m, m.update(tea.MouseClickMsg{X: x, Y: layout.OpenStart + 2*render.SidebarSessionRows + 1, Button: tea.MouseLeft}))
	require.That(t, m.sid() == "a", "card click did not focus")
	cs, cw := m.sideContent()
	closeX := cs + cw - 2
	m.update(tea.MouseMotionMsg{X: closeX, Y: layout.OpenStart + 1 + render.SidebarSessionRows})
	mustContain(t, m, "关闭")
	drain(t, m, m.update(tea.MouseClickMsg{X: closeX, Y: layout.OpenStart + render.SidebarSessionRows, Button: tea.MouseLeft}))
	var ref proto.SessionRef
	for {
		f := req(t, d)
		require.That(t, f.Method != proto.MethodSessionClose, "closing a tab stopped the session")
		if f.Method == proto.MethodSessionUnsubscribe {
			_ = json.Unmarshal(f.Params, &ref)
			break
		}
	}
	require.That(t, ref.Session == "old" && m.byHandle("old") == nil, ref)
	// The project rows open the project dropdown, anchored in the sidebar.
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	drain(t, m, m.update(tea.MouseClickMsg{X: x, Y: layout.ProjectRow, Button: tea.MouseLeft}))
	require.That(t, m.picker != nil, "project header did not open the project list")
	if b := m.pickerBox(); b.x < m.sideX() || b.x+b.width > m.sideX()+m.lay.sideW || b.y != layout.ProjectRow+1 {
		t.Fatalf("project list not anchored under the header: %+v side=%d", b, m.sideX())
	}
}

func TestSidebarWheel(t *testing.T) { bothSides(t, testSidebarWheel) }

func testSidebarWheel(t *testing.T, right bool) {
	m, _, _ := wideSideFixture(t, right)
	for i := range 30 {
		m.recent = append(m.recent, proto.SessionSummary{File: "/s/" + itoa(i) + ".jsonl", Name: "talk " + itoa(i), Modified: int64(1000 - i)})
	}
	_, layout := sideLayout(m)
	x := m.sideX() + 3
	m.update(tea.MouseWheelMsg{X: x, Y: layout.HistoryStart, Button: tea.MouseWheelDown})
	_, l := sideLayout(m)
	require.Thatf(t, l.HistoryOffset == 3, "history did not scroll: %+v", l)
}

func hoverRecentDelete(t *testing.T, m *Model) (x, y, width int) {
	t.Helper()
	m.recent = []proto.SessionSummary{{File: "/sessions/old.jsonl", Name: "Old talk", Modified: 1}}
	_, layout := sideLayout(m)
	move(m, m.sideX()+3, layout.HistoryStart)
	box, ok := m.sidebarTooltipBox()
	require.That(t, ok, "no tooltip")
	return box.deleteRect()
}

func TestSidebarDeleteFromTooltip(t *testing.T) { bothSides(t, testSidebarDeleteFromTooltip) }

func testSidebarDeleteFromTooltip(t *testing.T, right bool) {
	m, _, _ := wideSideFixture(t, right)
	dx, dy, _ := hoverRecentDelete(t, m)
	m.update(tea.MouseMotionMsg{X: dx + 1, Y: dy})
	mustContain(t, m, "删除")
	drain(t, m, m.update(tea.MouseClickMsg{X: dx + 1, Y: dy, Button: tea.MouseLeft}))
	p := m.top()
	require.That(t, p != nil && strings.Contains(p.message, "Old talk"), "delete did not ask for confirmation")
}

func focusAstra(t *testing.T, m *Model, d *fakeDaemon) *tab {
	t.Helper()
	route := fixtureRoute()
	route.RouteID, route.Model = "astra", "gpt-6-astra"
	panelModels(d, route)
	s := snapshot("a")
	s.Meta.Model = routeModel(route)
	s.Meta.Model.ContextWindow = 1000000
	s.Meta.ActiveRoute, s.Meta.SelectedRoute = route.RouteID, route.RouteID
	s.Meta.Thinking, s.Meta.SelectedThinking = "high", "high"
	d.on(proto.MethodSessionSubscribe, fixedReply(s, nil))
	return focusLive(t, m, d, "a")
}

func TestEditorFooterMatchesPiGoui(t *testing.T) {
	m, d := wideFixture(t)
	tb := focusAstra(t, m, d)
	tokens, percent := 124200, 12.4
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.Busy = false
		meta.Stats.ContextTokens, meta.Stats.ContextPercent = &tokens, &percent
		meta.Stats.Cost, meta.Stats.HasCost = 3.5, true
		meta.Git = &view.GitStatus{Branch: "main"}
	})
	footer := func(width int) string { return ansi.Strip(m.inputFooter(tb, width, 0)) }
	wide := footer(86)
	require.Thatf(t, strings.HasPrefix(wide, "12.4% 124.2K/1M · main   ") && strings.HasSuffix(wide, "   gpt-6-astra high"), "wide footer: %q", wide)
	for _, absent := range []string{"$", "/ 命令", "@ 文件", "shift+enter", "●", "发送", "换行"} {
		require.Thatf(t, !strings.Contains(wide, absent), "footer contains %q: %q", absent, wide)
	}
	// Narrowing keeps pi-goui's budget rules over the whole row: usage needs
	// room for itself plus 20 cells, the branch for the model, and the model
	// is truncated last.
	for w := 86; w >= 10; w-- {
		if f := footer(w); ansi.StringWidth(f) > w {
			t.Fatalf("width %d overflow: %q", w, f)
		}
	}
	for _, c := range []struct {
		width         int
		usage, branch bool
		model         string
	}{{86, true, true, "gpt-6-astra high"}, {40, true, false, "gpt-6-astra high"}, {30, false, true, "gpt-6-astra high"}, {20, false, false, "gpt-6-astra high"}, {10, false, false, "gpt-6… hi…"}} {
		f := footer(c.width)
		require.Thatf(t, strings.Contains(f, "12.4%") == c.usage && strings.Contains(f, "main") == c.branch && strings.Contains(f, c.model), "width %d: %q", c.width, f)
	}
	// The model area opens the model picker.
	screen(m)
	r := m.lay.model
	drain(t, m, m.update(tea.MouseClickMsg{X: m.lay.mainX + r.x, Y: r.y, Button: tea.MouseLeft}))
	expect(t, d, proto.MethodSessionModels, nil)
}

func TestBranchFromFSGitDropsStaleReplies(t *testing.T) {
	m, d := wideFixture(t)
	m.opts.Dashboard = config.DashboardLayout{{ID: "worktree", Hidden: true}}.Normalized()
	d.on(proto.MethodFSGit, func(f proto.Frame) (any, *proto.Error) {
		var p proto.FSGitParams
		_ = json.Unmarshal(f.Params, &p)
		return proto.FSGitResult{Git: &view.GitStatus{Branch: "br-" + baseName(p.Cwd)}}, nil
	})
	drain(t, m, m.requestGit())
	if g := m.branch(m.current()); g == nil || g.Branch != "br-project" {
		t.Fatalf("no branch without a session: %+v", g)
	}
	// A reply for an older request (or another directory) is ignored.
	m.gitReady(request{version: m.git.version - 1, cwd: "/project"}, proto.FSGitResult{Git: &view.GitStatus{Branch: "stale"}})
	require.That(t, m.branch(m.current()).Branch == "br-project", "stale reply applied")
	stale := request{version: m.git.version, cwd: m.git.cwd}
	drain(t, m, m.setProject("/other"))
	m.gitReady(stale, proto.FSGitResult{Git: &view.GitStatus{Branch: "stale"}})
	if g := m.branch(m.current()); g == nil || g.Branch != "br-other" {
		t.Fatalf("project switch: %+v", g)
	}
	// A daemon without fs.git: no branch, no error toast.
	d.on(proto.MethodFSGit, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnknownMethod, Message: "unknown method"}
	})
	m.toast = toast{}
	drain(t, m, m.requestGit())
	require.That(t, m.branch(m.current()) == nil && !m.toastActive(time.Now()), "missing fs.git surfaced")
	// A session's own Meta.Git wins.
	tb := focusLive(t, m, d, "a")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.Git = &view.GitStatus{Branch: "session-branch"} })
	if g := m.branch(tb); g == nil || g.Branch != "session-branch" {
		t.Fatalf("meta git ignored: %+v", g)
	}
}

func TestDialogCountdownUsesDaemonClock(t *testing.T) {
	m, _ := modelFixture(t)
	now := time.Now()
	m.setInfo(proto.DaemonInfo{Now: now.Add(10 * time.Minute).UnixMilli()})
	dl := m.dialogDeadline(proto.Dialog{Created: now.Add(10 * time.Minute).UnixMilli(), TimeoutMS: 30000})
	left := time.Until(dl)
	require.Thatf(t, left >= 25*time.Second && left <= 31*time.Second, "deadline not corrected for skew: %v", left)
}

func TestAssistantStatsFrozenAfterRun(t *testing.T) {
	m, d := wideFixture(t)
	tb := focusLive(t, m, d, "a")
	start := time.Now().Add(-3 * time.Second)
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.Working = view.Working{Active: true, Present: true, Started: start, Turn: 1, Output: 6}
	})
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.Busy = false
		meta.Working = view.Working{Present: true, Started: start, Ended: start.Add(3 * time.Second), Turn: 1, Output: 6}
	})
	require.Thatf(t, tb.assistantStats["block"] == "↓6 · 3s", "%+v", tb.assistantStats)
	mustContain(t, m, "↓6 · 3s", "✓ 1 turn")
}

func TestSidebarSettingMovesAndSaves(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	p := openSetting(t, m)
	p.selectValue("sidebar")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.opts.SidebarRight && m.sideX() == m.width-m.lay.sideW, "sidebar not moved right")
	if p, err := config.ReadPreferences().SidebarPosition(); p != "right" || err != nil {
		t.Fatal(p, err)
	}
	press(t, m, key(tea.KeyEnter))
	if p, _ := config.ReadPreferences().SidebarPosition(); m.opts.SidebarRight || m.sideX() != 0 || p != "left" {
		t.Fatal("sidebar not moved left")
	}
	noRequest(t, d)
}

// The tooltip's 删除 follows pi-goui: muted, text colour while pointed at,
// never the error colour.
func TestDeleteLabelIsNotRed(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, _, _ := wideSideFixture(t, right)
		dx, dy, _ := hoverRecentDelete(t, m)
		th := m.opts.Theme
		m.update(tea.MouseMotionMsg{X: dx - 1, Y: dy})
		if v := m.View().Content; !strings.Contains(v, paint(m.recentDeleteLabel(), th.Muted)) || strings.Contains(v, paint(m.recentDeleteLabel(), th.Error)) {
			t.Fatal("delete label not muted near the button")
		}
		m.update(tea.MouseMotionMsg{X: dx + 1, Y: dy})
		if v := m.View().Content; !strings.Contains(v, paint(m.recentDeleteLabel(), th.Text)) || strings.Contains(v, paint(m.recentDeleteLabel(), th.Error)) {
			t.Fatal("delete label not text-coloured under the pointer")
		}
	})
}

// hover moves the pointer like a terminal motion report and returns the
// OSC 22 shape the model now shows.
func hover(m *Model, x, y int) string {
	screen(m) // hit tests use the last frame, like clicks do
	m.Update(tea.MouseMotionMsg{X: x, Y: y})
	return m.pointerShape
}

func wantShape(t *testing.T, m *Model, x, y int, want, where string) {
	t.Helper()
	got := hover(m, x, y)
	require.Thatf(t, got == want, "%s (%d,%d): pointer %q, want %q", where, x, y, got, want)
}

func TestPointerOverDeleteButtons(t *testing.T) { bothSides(t, testPointerOverDelete) }

func testPointerOverDelete(t *testing.T, right bool) {
	m, d, _ := wideSideFixture(t, right)
	m.recent = []proto.SessionSummary{{File: "/sessions/old.jsonl", Name: "Old talk", Modified: 1}}
	_, layout := sideLayout(m)
	wantShape(t, m, m.sideX()+3, layout.HistoryStart, pointerHand, "history row")
	box, ok := m.sidebarTooltipBox()
	require.That(t, ok, "no tooltip")
	dx, dy, dw := box.deleteRect()
	for x := dx; x < dx+dw; x++ {
		wantShape(t, m, x, dy, pointerHand, "tooltip 删除")
	}
	require.That(t, strings.Contains(screen(m), "删除"), "delete button not shown")
	// The project ⋯ menu's 删除 action.
	projectDaemon(d, []proto.Project{{Name: "alpha", Cwd: "/a"}, {Name: "project", Cwd: "/project"}})
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	drain(t, m, m.openProjectPicker())
	screen(m)
	b := m.pickerBox()
	m.picker.more = b.start
	x, y, w := b.moreRect(b.start)
	require.That(t, w != 0, "no ⋯ menu room")
	del := y + 2 // projectActions: 置顶, 重命名, 删除
	require.Thatf(t, strings.Contains(ansi.Strip(strings.Split(screen(m), "\n")[del]), "删除"), "row %d is not the delete action", del)
	require.That(t, b.moreActionAt(b.start, x+1, del) == 2, "hit test does not resolve the delete action")
	wantShape(t, m, x+1, del, pointerHand, "project 删除")
	outside := render.Variant(right, b.x-3, b.x+b.width+2)
	wantShape(t, m, outside, b.y+b.height+1, pointerText, "outside the dropdown")
	m.picker = nil
	// The delete confirmation popup: its body is a target, outside is not.
	m.push(m.confirm("", "删除会话", "永久删除？", func(*Model) tea.Cmd { return nil }))
	screen(m)
	g := m.lay.popup
	wantShape(t, m, m.lay.mainX+g.x+1, g.y+g.optionY, pointerHand, "confirm option")
	wantShape(t, m, m.lay.mainX+g.x+1, max(0, g.y-2), pointerText, "above the popup")
}

func TestPointerRulesFollowPiGoui(t *testing.T) { bothSides(t, testPointerRules) }

func testPointerRules(t *testing.T, right bool) {
	m, _, _ := wideSideFixture(t, right)
	m.recent = []proto.SessionSummary{{File: "/sessions/old.jsonl", Name: "Old talk", Modified: 1}}
	ctx, layout := sideLayout(m)
	sx := m.sideX() + 3
	wantShape(t, m, sx, layout.ProjectRow, pointerHand, "project header")
	if ctx.ProjectCwd != "" {
		wantShape(t, m, sx, layout.ProjectRow+1, pointerHand, "project path")
	}
	wantShape(t, m, sx, layout.OpenStart, pointerHand, "session title")
	wantShape(t, m, sx, layout.OpenStart+1, pointerHand, "session details")
	wantShape(t, m, sx, layout.NewRow, pointerHand, "+ New session")
	// Blank sidebar rows are text; the sidebar border resizes it. On the
	// footer only the daemon selector is a target; the old settings cell is text.
	wantShape(t, m, sx, m.height-2, pointerText, "blank sidebar row")
	start, inner := m.sideContent()
	wantShape(t, m, start, m.height-1, pointerHand, "daemon button")
	wantShape(t, m, start+inner-1, m.height-1, pointerText, "former settings cell")
	wantShape(t, m, start+inner/2, m.height-1, pointerText, "footer gap")
	border := render.Variant(right, m.sideX(), m.sideX()+m.lay.sideW-1)
	wantShape(t, m, border, layout.ProjectRow, pointerResize, "sidebar border")
	// Main pane: transcript blank space and the editor are text, the footer
	// model is a target.
	mx := m.lay.mainX
	wantShape(t, m, mx+5, 1, pointerText, "transcript")
	wantShape(t, m, mx+5, m.lay.editorTop+1, pointerText, "editor")
	if r := m.lay.model; r.w > 0 {
		wantShape(t, m, mx+r.x, r.y, pointerHand, "footer model")
	} else {
		t.Fatal("footer model target missing")
	}
	wantShape(t, m, -1, 0, pointerText, "off screen")
}

func TestPointerEmitsOSC22OnlyOnChangeAndResetsOnQuit(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	require.That(t, m.updatePointer() == nil, "pointer shape sent before any mouse event")
	_, layout := sideLayout(m)
	m.side.pointerKnown, m.side.pointerX, m.side.pointerY = true, m.sideX()+3, layout.NewRow
	cmd := m.updatePointer()
	require.That(t, cmd != nil, "no OSC 22 for a new shape")
	if msg, ok := cmd().(tea.RawMsg); !ok || msg.Msg != ansi.SetPointerShape(pointerHand) {
		t.Fatalf("unexpected command result %#v", cmd())
	}
	require.That(t, m.updatePointer() == nil, "unchanged shape sent again")
	quit := m.quit()
	require.That(t, m.pointerShape == pointerDefault && quit != nil, "quit did not restore the default pointer")
	require.That(t, m.updatePointer() == nil, "a shape was sent after the reset on quit")
	// Without any pointer change, quitting needs no reset.
	m2, _ := wideFixture(t)
	if msg := m2.quit()(); msg != tea.Quit() {
		t.Fatalf("plain quit expected, got %#v", msg)
	}
}

func TestQuitPathsResetThePointer(t *testing.T) {
	m, _ := wideFixture(t)
	m.pointerShape = pointerHand
	typeText(t, m, "/quit")
	cmd := m.update(key(tea.KeyEnter))
	require.That(t, m.pointerShape == pointerDefault && m.quitting && cmd != nil, "/quit did not reset the pointer")
}

func TestPointerRecomputedAfterDisconnect(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	m.push(m.confirm("", "删除会话", "永久删除？", func(*Model) tea.Cmd { return nil }))
	screen(m)
	g := m.lay.popup
	x, y := m.lay.mainX+g.x+1, g.y+g.optionY
	wantShape(t, m, x, y, pointerHand, "confirm option")
	// The connection drops: popups close and the shape follows at once,
	// before any further mouse motion.
	m.Update(wireMsg{gen: m.generation, closed: true})
	require.Thatf(t, m.top() == nil && m.pointerShape == pointerText, "pointer %q after disconnect, popup %v", m.pointerShape, m.top() != nil)
}

func TestBranchLineCountsUseCurrentWorktree(t *testing.T) {
	m, d := wideFixture(t)
	onGit(d)
	tab := focusLive(t, m, d, "a")
	tab.snapshot.Meta.Git = &view.GitStatus{Branch: "main", Modified: 1}
	footer := func() string { return ansi.Strip(m.inputFooter(tab, 86, 0)) }
	syncDashboard(t, m)
	var query proto.FSGitParams
	expect(t, d, proto.MethodFSGit, &query)
	require.That(t, query.Cwd == tab.cwd && query.WithLines, query)
	require.That(t, strings.Contains(footer(), "main +12 −3 "), footer())
	require.That(t, !tab.snapshot.Meta.Git.LinesKnown, "modified session metadata")
	syncDashboard(t, m)
	noRequest(t, d)

	// A new branch must not borrow totals for the previous checkout.
	tab.snapshot.Meta.Git = &view.GitStatus{Branch: "topic", Staged: 1}
	require.That(t, !strings.Contains(footer(), "+12"), footer())
	syncDashboard(t, m)
	expect(t, d, proto.MethodFSGit, &query)
	require.That(t, !strings.Contains(footer(), "+12"), "mismatched branch", footer())

	// The session may be outside the selected project.
	tab.cwd, tab.snapshot.Meta.Cwd = "/other", "/other"
	tab.snapshot.Meta.Git = &view.GitStatus{Branch: "other-branch", Modified: 1}
	require.That(t, !strings.Contains(footer(), "+12"), "wrong cwd", footer())
	syncDashboard(t, m)
	expect(t, d, proto.MethodFSGit, &query)
	require.That(t, query.Cwd == "/other" && query.WithLines && strings.Contains(footer(), "other-branch +12 −3"), query, footer())

	tab.snapshot.Meta.Git = &view.GitStatus{Branch: "other-branch"}
	require.That(t, !strings.Contains(footer(), "+12"), "clean worktree kept old counts", footer())
	syncDashboard(t, m)
	noRequest(t, d)
}

func TestBranchLineCountsLayout(t *testing.T) {
	m, d := wideFixture(t)
	tab := focusLive(t, m, d, "a")
	for _, tc := range []struct {
		added, removed int
		known          bool
		want           string
	}{
		{12, 3, true, "main +12 −3"}, {1, 0, true, "main +1"},
		{0, 1000, true, "main −1000"}, {0, 0, true, "main"}, {12, 3, false, "main"},
	} {
		tab.snapshot.Meta.Git = &view.GitStatus{Branch: "main", AddedLines: tc.added, DeletedLines: tc.removed, LinesKnown: tc.known}
		full := m.inputFooter(tab, 86, 9)
		// Session state sits on the left, apart from the model on the right.
		plain := ansi.Strip(full)
		require.That(t, strings.Contains(plain, tc.want+"   ") && strings.HasSuffix(plain, "   fixture medium"), full)
		if tc.added == 12 && tc.known {
			require.That(t, strings.Contains(full, paint("+12", m.opts.Theme.Success)) && strings.Contains(full, paint("−3", m.opts.Theme.Error)), full)
		}
		for width := 10; width < 110; width++ {
			footer := m.inputFooter(tab, width, 9)
			require.Thatf(t, ansi.StringWidth(footer) == width, "width %d: %q", width, footer)
			r := m.lay.model
			require.That(t, r.x-2+r.w == width && !strings.Contains(ansi.Cut(footer, r.x-2, width), "−"), "Git overlaps model", width)
		}
	}
}

func TestBranchLineCountsShareDashboardRead(t *testing.T) {
	m, d := wideFixture(t)
	onGit(d)
	drain(t, m, tea.Batch(m.requestGit(), m.ensureDashboard()))
	var query proto.FSGitParams
	expect(t, d, proto.MethodFSGit, &query)
	require.That(t, query.WithLines, "plain and detailed queries were not merged")
	expect(t, d, proto.MethodDashboardSubscribe, nil)
	footer := ansi.Strip(m.inputFooter(m.cur, 86, 0))
	require.That(t, strings.Contains(footer, "main +12 −3"), footer)
	syncDashboard(t, m)
	noRequest(t, d)

	// The same daemon can change branches while we are disconnected.
	m.generation++
	cmd := m.ensureDashboard()
	require.That(t, m.footerGit(m.cur) == nil, "old worktree after reconnect")
	drain(t, m, cmd)
	expect(t, d, proto.MethodFSGit, nil)
	require.That(t, m.footerGit(m.cur).AddedLines == 12)
}

func TestBranchLineCountsForgetHiddenWorktree(t *testing.T) {
	m, d := wideFixture(t)
	onGit(d)
	syncDashboard(t, m)
	require.That(t, m.footerGit(m.cur).AddedLines == 12)
	m.opts.Dashboard = config.DashboardLayout{{ID: "worktree", Hidden: true}}.Normalized()
	d.on(proto.MethodFSGit, func(proto.Frame) (any, *proto.Error) {
		return proto.FSGitResult{Git: &view.GitStatus{Branch: "topic"}}, nil
	})
	drain(t, m, m.setProject("/other"))
	drain(t, m, m.setProject("/project"))
	g := m.footerGit(m.cur)
	require.That(t, g != nil && g.Branch == "topic" && g.AddedLines == 0, g)
}

func fire(t *testing.T, cmd tea.Cmd, limit time.Duration) tea.Msg {
	t.Helper()
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case msg := <-done:
		return msg
	case <-time.After(limit):
		t.Fatalf("command did not fire within %s", limit)
		return nil
	}
}

func TestBranchLineCountsRefreshAfterShortRun(t *testing.T) {
	m, d := wideFixture(t)
	var queries atomic.Int32
	d.on(proto.MethodFSGit, func(proto.Frame) (any, *proto.Error) {
		g := &view.GitStatus{Branch: "main", Modified: 1, LinesKnown: true, AddedLines: 12, DeletedLines: 3}
		if queries.Add(1) > 1 {
			g.AddedLines, g.DeletedLines = 40, 7
		}
		return proto.FSGitResult{Git: g}, nil
	})
	tab := focusLive(t, m, d, "a")
	tab.snapshot.Meta.Git = &view.GitStatus{Branch: "main", Modified: 1}
	tab.snapshot.Meta.Busy = true
	footer := func() string { return ansi.Strip(m.inputFooter(tab, 86, 0)) }
	syncDashboard(t, m)
	expect(t, d, proto.MethodFSGit, nil)
	baseline := queries.Load()
	require.That(t, strings.Contains(footer(), "main +12 −3"), footer())

	// The run ended before the query throttle expired. Only one wake is
	// needed, even when more changes arrive before the follow-up read.
	tab.snapshot.Meta.Busy = false
	m.dash.gitChecked = time.Now().Add(100*time.Millisecond - worktreeEvery)
	wake := m.ensureDashboard()
	require.That(t, wake != nil && m.dash.gitWake)
	tab.snapshot.Meta.Git.Modified++
	require.That(t, m.ensureDashboard() == nil)
	noRequest(t, d)

	msg := fire(t, wake, 2*time.Second)
	_, ok := msg.(worktreeWake)
	require.Thatf(t, ok, "expected worktreeWake, got %T", msg)
	_, cmd := m.Update(msg)
	drain(t, m, cmd)
	require.Thatf(t, queries.Load() == baseline+1, "got %d Git queries, want %d", queries.Load(), baseline+1)
	got := footer()
	require.That(t, strings.Contains(got, "main +40 −7") && !strings.Contains(got, "+12"), got)
	require.That(t, !m.dash.gitWake && m.ensureDashboard() == nil)
	syncDashboard(t, m)
	require.Thatf(t, queries.Load() == baseline+1, "extra Git query after refresh: %d", queries.Load())
}
