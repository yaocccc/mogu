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
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// Layout and input tests: sidebar geometry and targets, pointer shapes,
// the editor footer and branch lookup.

func wideFixture(t *testing.T) (*Model, *fakeDaemon) {
	m, d := modelFixture(t)
	m.update(tea.WindowSizeMsg{Width: 120, Height: 36})
	return m, d
}

// wideLiveFixture is a wide model focused on live session "a".
func wideLiveFixture(t *testing.T) (*Model, *fakeDaemon, *tab) {
	m, d := wideFixture(t)
	return m, d, focusLive(t, m, d, "a")
}

func sideLayout(m *Model) (render.SidebarContext, render.SidebarLayout) {
	screen(m) // lay out the frame first
	ctx, _ := m.sidebarContext(m.height)
	return ctx, render.SidebarGeometry(m.height, ctx)
}

func TestSidebarIsOnTheLeft(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	rows := strings.Split(screen(m), "\n")
	if c := strings.Index(rows[0], "●"); c < 0 || ansi.StringWidth(rows[0][:c]) > 2 {
		t.Fatalf("daemon not in a left sidebar: %q", rows[0])
	}
	last := rows[len(rows)-1]
	require.Thatf(t, strings.HasSuffix(strings.TrimRight(ansi.Strip(last), " "), "┘"), "editor frame not at the right edge: %q", last)
}

func TestSidebarTargets(t *testing.T) {
	m, d := wideFixture(t)
	m.acceptLive(nil) // These sessions are started after connecting.
	focusLive(t, m, d, "a")
	drain(t, m, event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{
		{Session: "a", LogicalID: "a", Title: "Alpha", File: "/sessions/a.jsonl", Cwd: "/project", Status: proto.StatusIdle, Phase: proto.PhaseLive},
		{Session: "b", LogicalID: "b", Title: "Beta", File: "/sessions/b.jsonl", Cwd: "/project", Status: proto.StatusIdle, Phase: proto.PhaseLive},
	}}))
	now := time.Now()
	m.recent = []proto.SessionSummary{
		{LogicalID: "old", File: "/sessions/old.jsonl", Title: "Old talk", Cwd: "/project", Modified: now.Add(-3 * time.Hour).UnixMilli()},
		{LogicalID: "child", ParentLogicalID: "old", File: "/sessions/child.jsonl", Title: "Child talk", ParentFile: "/sessions/old.jsonl", Cwd: "/project", Modified: now.Add(-time.Hour).UnixMilli()},
		{LogicalID: "b", File: "/sessions/b.jsonl", IndexName: "Beta", Title: "Beta", Cwd: "/project", Modified: now.UnixMilli()},
		{LogicalID: "a", IndexName: "Alpha", Title: "Alpha", File: "/sessions/a.jsonl"},
	}
	const x = 3
	rows := strings.Split(screen(m), "\n")
	// Ordinary forks share the same project and title column as their parent.
	want := []string{"project/Beta", "project/Old talk", "project/Child talk"}
	for i, w := range want {
		y := historyY(m, []string{"b", "old", "child"}[i])
		require.Thatf(t, strings.HasPrefix(rows[y], "   "+w), "history row %d = %q, want %q", i, rows[y], w)
	}
	// Hovering a history row shows its tooltip; the row gets the card background.
	m.update(tea.MouseMotionMsg{X: x, Y: historyY(m, "old")})
	require.That(t, strings.Contains(m.View().Content, "\x1b[48;2;57;64;66m"), "hovered history row not highlighted")
	mustContain(t, m, time.UnixMilli(m.recent[0].Modified).Local().Format("2006-01-02 15:04"))
	// Clicking a closed history row opens it; an open one focuses its handle.
	drain(t, m, m.update(tea.MouseClickMsg{X: x, Y: historyY(m, "old"), Button: tea.MouseLeft}))
	var open proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &open)
	require.That(t, open.LogicalID == "old" && open.File == "", open)
	expect(t, d, proto.MethodSessionSubscribe, nil)
	// Opening a row leaves other rows in place.
	require.That(t, strings.Contains(rowsOf(m)[historyY(m, "b")], "Beta"))
	// A running session with a file opens the same (shared) handle.
	drain(t, m, m.update(tea.MouseClickMsg{X: x, Y: historyY(m, "b"), Button: tea.MouseLeft}))
	expect(t, d, proto.MethodSessionOpen, &open)
	require.Thatf(t, m.sid() == "b" && open.LogicalID == "b" && open.File == "", "running history row did not attach to its handle: %q", m.sid())
	expect(t, d, proto.MethodSessionSubscribe, nil)
	// Clicking it again focuses the existing tab.
	drain(t, m, focusTab(m, "a"))

	require.That(t, strings.Contains(rowsOf(m)[historyY(m, "b")], "Beta"))
	drain(t, m, m.update(tea.MouseClickMsg{X: x, Y: historyY(m, "b"), Button: tea.MouseLeft}))
	require.That(t, m.sid() == "b" && len(m.tabs) == 3, "second open added a tab")
	// Clicking anywhere on a card focuses it, including the right edge.
	drain(t, m, m.update(tea.MouseClickMsg{X: x, Y: historyY(m, "a"), Button: tea.MouseLeft}))
	require.That(t, m.sid() == "a", "card click did not focus")
	cs, cw := m.sideContent()
	closeX := cs + cw - 2
	m.update(tea.MouseMotionMsg{X: closeX, Y: historyY(m, "old")})
	drain(t, m, m.update(tea.MouseClickMsg{X: closeX, Y: historyY(m, "old"), Button: tea.MouseLeft}))
	require.That(t, m.sid() == "old" && len(m.tabs) == 3, "right edge removed the session")
	for _, f := range queued(d) {
		require.That(t, f.Method != proto.MethodSessionClose && f.Method != proto.MethodSessionUnsubscribe, f.Method)
	}
	// Project management is a hover action on the project row.
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	m.opts.SidebarByProject = true
	_, layout := sideLayout(m)
	clickX, clickY := cs+cw-6, layout.HistoryStart+1 // left cell of the ⋯ hit area
	m.update(tea.MouseMotionMsg{X: clickX + 1, Y: clickY})
	mustContain(t, m, "⋯")
	clickAt(t, m, clickX, clickY)
	require.That(t, m.picker != nil && m.picker.more >= 0, "project management did not open")
	projectRow := strings.Split(m.View().Content, "\n")[layout.HistoryStart+1]
	require.That(t, strings.Contains(projectRow, "\x1b[48;2;"), "open menu lost its project highlight")
	b := m.pickerBox()
	if b.x != clickX+1 || b.x+b.width > m.width || b.y != clickY+1 || !b.framed || b.height != len(projectActions)+2 {
		t.Fatalf("project actions not anchored right and below the click: %+v", b)
	}
	move(m, b.x+b.width-2, b.y+2)
	screen(m)
	require.That(t, m.pickerBox().x == b.x, "moving the pointer moved the menu")
	clickAt(t, m, b.x+b.width-2, b.y+2)
	require.That(t, m.form != nil && m.form.rename != nil, "rename outside the sidebar did not activate")
}

func TestSidebarWheel(t *testing.T) {
	m, _, _ := wideLiveFixture(t)
	for i := range 30 {
		m.recent = append(m.recent, proto.SessionSummary{File: "/s/" + itoa(i) + ".jsonl", Title: "talk " + itoa(i), Modified: int64(1000 - i)})
	}
	drain(t, m, recentButton(t, m, render.HistoryMore))
	_, layout := sideLayout(m)
	m.update(tea.MouseWheelMsg{X: 3, Y: layout.HistoryStart, Button: tea.MouseWheelDown})
	_, l := sideLayout(m)
	require.Thatf(t, l.HistoryOffset == 3, "history did not scroll: %+v", l)
}

func hoverRecentDelete(t *testing.T, m *Model) (x, y, width int) {
	t.Helper()
	m.recent = []proto.SessionSummary{{File: "/sessions/old.jsonl", Title: "Old talk", Modified: 1}}
	move(m, 3, historyY(m, "/sessions/old.jsonl"))
	box, ok := m.sidebarTooltipBox()
	require.That(t, ok, "no tooltip")
	return box.deleteRect()
}

func TestSidebarDeleteFromTooltip(t *testing.T) {
	m, _, _ := wideLiveFixture(t)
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
	s.Meta.ActiveRoute = route.RouteID
	s.Meta.Thinking, s.Meta.ActiveThinking = "high", "high"
	d.on(proto.MethodSessionSubscribe, fixedReply(s, nil))
	return focusLive(t, m, d, "a")
}

func TestEditorFooterAndMessageHeader(t *testing.T) {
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
	header := rowsOf(m)[0]
	require.Thatf(t, strings.Contains(header, " 12.4%   main"), "header: %q", header)
	require.Thatf(t, strings.HasSuffix(wide, "   gpt-6-astra high"), "wide footer: %q", wide)
	for _, absent := range []string{"$", "/ 命令", "@ 文件", "shift+enter", "●", "12.4%", "main"} {
		require.Thatf(t, !strings.Contains(wide, absent), "footer contains %q: %q", absent, wide)
	}
	// The model is still truncated last.
	for w := 86; w >= 10; w-- {
		if f := footer(w); ansi.StringWidth(f) > w {
			t.Fatalf("width %d overflow: %q", w, f)
		}
	}
	for _, c := range []struct {
		width int
		model string
	}{{86, "gpt-6-astra high"}, {40, "gpt-6-astra high"}, {30, "gpt-6-astra high"}, {20, "gpt-6-astra high"}, {10, "gpt-6… hi…"}} {
		f := footer(c.width)
		require.Thatf(t, strings.Contains(f, c.model), "width %d: %q", c.width, f)
	}
	// The model area opens the model picker.
	screen(m)
	r := m.lay.model
	drain(t, m, m.update(tea.MouseClickMsg{X: m.lay.mainX + r.x, Y: r.y, Button: tea.MouseLeft}))
	expect(t, d, proto.MethodSessionModels, nil)
}

func onGit(d *fakeDaemon) {
	d.on(proto.MethodFSGit, func(f proto.Frame) (any, *proto.Error) {
		var p proto.FSGitParams
		_ = json.Unmarshal(f.Params, &p)
		g := &view.GitStatus{Branch: "main", ChangedFiles: 1, Modified: 1}
		if p.Cwd == "/other" {
			g.Branch = "other-branch"
		}
		if p.WithLines {
			g.LinesKnown, g.AddedLines, g.DeletedLines = true, 12, 3
		}
		return proto.FSGitResult{Git: g}, nil
	})
}

func TestBranchFromFSGitDropsStaleReplies(t *testing.T) {
	m, d := wideFixture(t)
	d.on(proto.MethodFSGit, func(f proto.Frame) (any, *proto.Error) {
		var p proto.FSGitParams
		_ = json.Unmarshal(f.Params, &p)
		return proto.FSGitResult{Git: &view.GitStatus{Branch: "br-" + baseName(p.Cwd)}}, nil
	})
	drain(t, m, m.requestGit())
	if g := m.branch(m.cur); g == nil || g.Branch != "br-project" {
		t.Fatalf("no branch without a session: %+v", g)
	}
	// A reply for an older request (or another directory) is ignored.
	m.gitReady(request{version: m.git.version - 1, cwd: "/project"}, proto.FSGitResult{Git: &view.GitStatus{Branch: "stale"}})
	require.That(t, m.branch(m.cur).Branch == "br-project", "stale reply applied")
	stale := request{version: m.git.version, cwd: m.git.cwd}
	drain(t, m, m.setProject("/other"))
	m.gitReady(stale, proto.FSGitResult{Git: &view.GitStatus{Branch: "stale"}})
	if g := m.branch(m.cur); g == nil || g.Branch != "br-other" {
		t.Fatalf("project switch: %+v", g)
	}
	// A daemon without fs.git: no branch, no error toast.
	d.on(proto.MethodFSGit, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnknownMethod, Message: "unknown method"}
	})
	m.toast = toast{}
	drain(t, m, m.requestGit())
	require.That(t, m.branch(m.cur) == nil && !m.toastActive(time.Now()), "missing fs.git surfaced")
	// A session's own Meta.Git wins.
	tb := focusLive(t, m, d, "a")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.Git = &view.GitStatus{Branch: "session-branch"} })
	if g := m.branch(tb); g == nil || g.Branch != "session-branch" {
		t.Fatalf("meta git ignored: %+v", g)
	}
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

	// A new request can settle while the previous reply is still last.
	tb.snapshot.Meta.Working = view.Working{
		Present: true, LineOnly: true, Turn: 2, Output: 91,
		Started: start, Ended: start.Add(4 * time.Second),
	}
	tb.saveAssistantStats()
	require.That(t, tb.assistantStats["block"] == "↓6 · 3s", tb.assistantStats)
	mustContain(t, m, "✓ 2 turns", "↓91")
}

// The tooltip's 删除 is muted, then uses the text colour on hover,
// never the error colour.
func TestDeleteLabelIsNotRed(t *testing.T) {
	m, _, _ := wideLiveFixture(t)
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

func TestPointerOverDeleteButtons(t *testing.T) {
	m, d, _ := wideLiveFixture(t)
	m.recent = []proto.SessionSummary{{File: "/sessions/old.jsonl", Title: "Old talk", Modified: 1}}
	wantShape(t, m, 3, historyY(m, "/sessions/old.jsonl"), pointerHand, "history row")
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
	wantShape(t, m, b.x+b.width+2, b.y+b.height+1, pointerText, "outside the dropdown")
	m.picker = nil
	// The delete confirmation popup: its body is a target, outside is not.
	m.push(m.confirm("", "删除会话", "永久删除？", func(*Model) tea.Cmd { return nil }))
	screen(m)
	g := m.lay.popup
	wantShape(t, m, m.lay.mainX+g.x+1, g.y+g.optionY, pointerHand, "confirm option")
	wantShape(t, m, m.lay.mainX+g.x+1, max(0, g.y-2), pointerText, "above the popup")
}

func TestPointerRulesForInteractiveTargets(t *testing.T) {
	m, _, _ := wideLiveFixture(t)
	m.recent = []proto.SessionSummary{{File: "/sessions/old.jsonl", Title: "Old talk", Modified: 1}}
	_, layout := sideLayout(m)
	const sx = 3
	wantShape(t, m, sx, layout.DaemonRow, pointerHand, "daemon")
	wantShape(t, m, sx, layout.HistoryStart, pointerHand, "section")
	wantShape(t, m, sx, historyY(m, "/sessions/old.jsonl"), pointerHand, "session title")
	wantShape(t, m, sx, layout.NewRow, pointerHand, "+ New session")
	wantShape(t, m, sx, m.height-2, pointerText, "blank sidebar row")
	start, inner := m.sideContent()
	wantShape(t, m, start-1, layout.NewRow, pointerHand, "New session left padding")
	wantShape(t, m, start-1, layout.NewRow+1, pointerHand, "New lower padding")
	wantShape(t, m, start-1, historyY(m, "/sessions/old.jsonl"), pointerText, "session left margin")
	wantShape(t, m, start, m.height-1, pointerHand, "settings button")
	wantShape(t, m, start+inner-1, layout.DaemonRow, pointerHand, "search button")
	wantShape(t, m, start+inner/2, m.height-1, pointerText, "footer gap")
	wantShape(t, m, m.lay.sideW-1, layout.DaemonRow, pointerResize, "sidebar border")
	// Main pane: transcript blank space and the editor are text, the footer
	// model is a target.
	mx := m.lay.mainX
	wantShape(t, m, mx+5, m.lay.bodyTop+1, pointerText, "transcript")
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
	m.side.pointerKnown, m.side.pointerX, m.side.pointerY = true, 3, layout.NewRow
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
	header := func() string { return ansi.Strip(m.messageHeader(tab, 86)) }
	drain(t, m, m.ensureHeaderGit())
	var query proto.FSGitParams
	expect(t, d, proto.MethodFSGit, &query)
	require.That(t, query.Cwd == tab.cwd && query.WithLines, query)
	require.That(t, strings.Contains(header(), "main +12-3"), header())
	require.That(t, !tab.snapshot.Meta.Git.LinesKnown, "modified session metadata")
	drain(t, m, m.ensureHeaderGit())
	noRequest(t, d)

	// A new branch must not borrow totals for the previous checkout.
	stale := request{cwd: tab.cwd, version: m.git.lines.version}
	tab.snapshot.Meta.Git = &view.GitStatus{Branch: "topic", Staged: 1}
	require.That(t, !strings.Contains(header(), "+12"), header())
	drain(t, m, m.ensureHeaderGit())
	expect(t, d, proto.MethodFSGit, &query)
	require.That(t, !strings.Contains(header(), "+12"), "mismatched branch", header())

	// The session may be outside the selected project.
	tab.cwd, tab.snapshot.Meta.Cwd = "/other", "/other"
	tab.snapshot.Meta.Git = &view.GitStatus{Branch: "other-branch", Modified: 1}
	require.That(t, !strings.Contains(header(), "+12"), "wrong cwd", header())
	drain(t, m, m.ensureHeaderGit())
	expect(t, d, proto.MethodFSGit, &query)
	m.worktreeReady(stale, &view.GitStatus{Branch: "stale"})
	require.That(t, query.Cwd == "/other" && query.WithLines && strings.Contains(header(), "other-branch +12-3"), query, header())

	tab.snapshot.Meta.Git = &view.GitStatus{Branch: "other-branch"}
	require.That(t, !strings.Contains(header(), "+12"), "clean worktree kept old counts", header())
	drain(t, m, m.ensureHeaderGit())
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
		{12, 3, true, "main +12-3"}, {1, 0, true, "main +1"},
		{0, 1000, true, "main -1000"}, {0, 0, true, "main"}, {12, 3, false, "main"},
	} {
		tab.snapshot.Meta.Git = &view.GitStatus{Branch: "main", AddedLines: tc.added, DeletedLines: tc.removed, LinesKnown: tc.known}
		full := m.messageHeader(tab, 86)
		require.That(t, strings.HasSuffix(ansi.Strip(full), " "+tc.want+"   "), full)
		require.That(t, strings.HasSuffix(ansi.Strip(m.inputFooter(tab, 86, 9)), "   fixture high"), "model missing")
		if tc.added == 12 && tc.known {
			require.That(t, strings.Contains(full, paint("+12", m.opts.Theme.Success)) && strings.Contains(full, paint("-3", m.opts.Theme.Error)), full)
		}
		for width := 10; width < 110; width++ {
			header := m.messageHeader(tab, width)
			require.Thatf(t, ansi.StringWidth(header) == width, "width %d: %q", width, header)
			footer := m.inputFooter(tab, width, 9)
			require.Thatf(t, ansi.StringWidth(footer) == width, "width %d: %q", width, footer)
			r := m.lay.model
			require.That(t, r.x-2+r.w == width && !strings.Contains(ansi.Cut(footer, r.x-2, width), "-"), "Git overlaps model", width)
		}
	}
}

func TestBranchLineCountsFollowPreview(t *testing.T) {
	m, d := wideFixture(t)
	onGit(d)
	drain(t, m, tea.Batch(m.requestGit(), m.ensureHeaderGit()))
	var query proto.FSGitParams
	expect(t, d, proto.MethodFSGit, &query)
	require.That(t, !query.WithLines, query)
	drain(t, m, m.ensureHeaderGit())
	expect(t, d, proto.MethodFSGit, &query)
	require.That(t, query.WithLines, query)
	header := ansi.Strip(m.messageHeader(m.cur, 86))
	require.That(t, strings.Contains(header, "main +12-3"), header)
	drain(t, m, m.ensureHeaderGit())
	noRequest(t, d)

	// The same daemon can change branches while we are disconnected.
	m.generation++
	cmd := m.ensureHeaderGit()
	require.That(t, m.headerGit(m.cur) == nil, "old worktree after reconnect")
	drain(t, m, tea.Batch(cmd, m.requestGit()))
	expect(t, d, proto.MethodFSGit, nil)
	drain(t, m, m.ensureHeaderGit())
	expect(t, d, proto.MethodFSGit, nil)
	require.That(t, m.headerGit(m.cur).AddedLines == 12)
}

func TestBranchLineCountsForgetPreviousProject(t *testing.T) {
	m, d := wideFixture(t)
	onGit(d)
	drain(t, m, m.ensureHeaderGit())
	drain(t, m, m.requestGit())
	drain(t, m, m.ensureHeaderGit())
	require.That(t, m.headerGit(m.cur).AddedLines == 12)
	d.on(proto.MethodFSGit, func(proto.Frame) (any, *proto.Error) {
		return proto.FSGitResult{Git: &view.GitStatus{Branch: "topic"}}, nil
	})
	drain(t, m, m.setProject("/other"))
	drain(t, m, m.setProject("/project"))
	g := m.headerGit(m.cur)
	require.That(t, g != nil && g.Branch == "topic" && g.AddedLines == 0, g)
	require.That(t, m.ensureHeaderGit() == nil, "clean project requested line counts")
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
	header := func() string { return ansi.Strip(m.messageHeader(tab, 86)) }
	drain(t, m, m.ensureHeaderGit())
	expect(t, d, proto.MethodFSGit, nil)
	baseline := queries.Load()
	require.That(t, strings.Contains(header(), "main +12-3"), header())

	// The run ended before the query throttle expired. Only one wake is
	// needed, even when more changes arrive before the follow-up read.
	tab.snapshot.Meta.Busy = false
	m.git.lines.checked = time.Now().Add(100*time.Millisecond - worktreeEvery)
	wake := m.ensureHeaderGit()
	require.That(t, wake != nil && m.git.lines.wake)
	tab.snapshot.Meta.Git.Modified++
	require.That(t, m.ensureHeaderGit() == nil)
	noRequest(t, d)

	msg := fire(t, wake, 2*time.Second)
	_, ok := msg.(worktreeWake)
	require.Thatf(t, ok, "expected worktreeWake, got %T", msg)
	_, cmd := m.Update(msg)
	drain(t, m, cmd)
	require.Thatf(t, queries.Load() == baseline+1, "got %d Git queries, want %d", queries.Load(), baseline+1)
	got := header()
	require.That(t, strings.Contains(got, "main +40-7") && !strings.Contains(got, "+12"), got)
	require.That(t, !m.git.lines.wake && m.ensureHeaderGit() == nil)
	drain(t, m, m.ensureHeaderGit())
	require.Thatf(t, queries.Load() == baseline+1, "extra Git query after refresh: %d", queries.Load())
}
