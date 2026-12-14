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
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// Tests for the pi-goui look: sidebar geometry and targets, the editor
// footer, branch lookup and the daemon clock offset.

func wideFixture(t *testing.T) (*Model, *fakeDaemon) {
	m, d := modelFixture(t)
	m.update(tea.WindowSizeMsg{Width: 120, Height: 36})
	return m, d
}

// bothSides runs a sidebar test with the sidebar on the left (default) and
// on the right.
func bothSides(t *testing.T, test func(t *testing.T, right bool)) {
	for _, right := range []bool{false, true} {
		name := "left"
		if right {
			name = "right"
		}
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
	if last := rows[len(rows)-1]; !strings.HasSuffix(strings.TrimRight(ansi.Strip(last), " "), "┘") {
		t.Fatalf("editor frame not at the right edge: %q", last)
	}
	m.opts.SidebarRight = true
	rows = strings.Split(screen(m), "\n")
	if c := strings.Index(rows[0], "project"); c < 0 || ansi.StringWidth(rows[0][:c]) < 90 {
		t.Fatalf("project header not in a right sidebar: %q", rows[0])
	}
	if !strings.Contains(rows[len(rows)-1], "┘") || strings.Index(rows[len(rows)-1], "└") != 0 {
		t.Fatalf("editor frame not at the left edge: %q", rows[len(rows)-1])
	}
}

func TestSidebarTargets(t *testing.T) { bothSides(t, testSidebarTargets) }

func testSidebarTargets(t *testing.T, right bool) {
	m, d := wideFixture(t)
	m.acceptLive(nil) // These sessions are started after connecting.
	m.opts.SidebarRight = right
	focusLive(t, m, d, "a")
	drain(t, m, event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{
		{Session: "a", Title: "Alpha", File: "/sessions/a.jsonl", Cwd: "/project", Status: proto.StatusIdle, Phase: proto.PhaseLive},
		{Session: "b", Title: "Beta", File: "/sessions/b.jsonl", Cwd: "/project", Status: proto.StatusIdle, Phase: proto.PhaseLive},
	}}))
	now := time.Now()
	m.recent = []proto.SessionSummary{
		{File: "/sessions/old.jsonl", Name: "Old talk", Cwd: "/project", Modified: now.Add(-3 * time.Hour).UnixMilli()},
		{File: "/sessions/child.jsonl", Name: "Child talk", ParentFile: "/sessions/old.jsonl", Cwd: "/project", Modified: now.Add(-time.Hour).UnixMilli()},
		{File: "/sessions/b.jsonl", Name: "Beta", Cwd: "/project", Modified: now.UnixMilli()},
	}
	_, layout := sideLayout(m)
	x := m.sideX() + 3
	rows := strings.Split(screen(m), "\n")
	// Threaded RECENTS: newest family first, the child indented under its parent.
	want := []string{"Beta", "Old talk", "↳ Child talk"}
	for i, w := range want {
		if !strings.Contains(rows[layout.HistoryStart+i], w) {
			t.Fatalf("history row %d = %q, want %q", i, rows[layout.HistoryStart+i], w)
		}
	}
	// Hovering a history row shows its tooltip; the row gets the card background.
	m.update(tea.MouseMotionMsg{X: x, Y: layout.HistoryStart + 1})
	require.That(t, strings.Contains(m.View().Content, "\x1b[48;2;57;64;66m"), "hovered history row not highlighted")
	mustContain(t, m, time.UnixMilli(m.recent[0].Modified).Local().Format("2006-01-02 15:04"))
	// Clicking a closed history row opens it; an open one focuses its handle.
	drain(t, m, m.update(tea.MouseClickMsg{X: x, Y: layout.HistoryStart + 1, Button: tea.MouseLeft}))
	var open proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &open)
	require.That(t, open.File == "/sessions/old.jsonl", open)
	expect(t, d, proto.MethodSessionSubscribe, nil)
	// A running session with a file opens the same (shared) handle.
	drain(t, m, m.update(tea.MouseClickMsg{X: x, Y: layout.HistoryStart, Button: tea.MouseLeft}))
	expect(t, d, proto.MethodSessionOpen, &open)
	if m.sid() != "b" || open.File != "/sessions/b.jsonl" {
		t.Fatalf("running history row did not attach to its handle: %q", m.sid())
	}
	expect(t, d, proto.MethodSessionSubscribe, nil)
	// Clicking it again focuses the existing tab.
	drain(t, m, focusTab(m, "a"))
	drain(t, m, m.update(tea.MouseClickMsg{X: x, Y: layout.HistoryStart, Button: tea.MouseLeft}))
	require.That(t, m.sid() == "b" && len(m.tabs) == 3, "second open added a tab")
	// Cards are this client's tabs: clicking focuses; hovering reveals 关闭
	// and clicking it closes the tab (unsubscribe, never session.close).
	_, layout = sideLayout(m)
	drain(t, m, m.update(tea.MouseClickMsg{X: x, Y: layout.OpenStart + 1, Button: tea.MouseLeft}))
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
			_ = jsonUnmarshal(f.Params, &ref)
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

func TestSidebarWheelAndTodoTooltip(t *testing.T) { bothSides(t, testSidebarWheelAndTodoTooltip) }

func testSidebarWheelAndTodoTooltip(t *testing.T, right bool) {
	m, d := wideFixture(t)
	m.opts.SidebarRight = right
	focusLive(t, m, d, "a")
	for i := range 30 {
		m.recent = append(m.recent, proto.SessionSummary{File: "/s/" + itoa(i) + ".jsonl", Name: "talk " + itoa(i), Modified: int64(1000 - i)})
	}
	var plan []view.PlanStep
	for i := range 14 {
		plan = append(plan, view.PlanStep{ID: itoa(i), Goal: "step " + itoa(i) + strings.Repeat(" long goal", 8), Status: "pending"})
	}
	planInSidebar(m)
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.Plan = plan })
	_, layout := sideLayout(m)
	x := m.sideX() + 3
	m.update(tea.MouseWheelMsg{X: x, Y: layout.HistoryStart, Button: tea.MouseWheelDown})
	if _, l := sideLayout(m); l.HistoryOffset != 3 {
		t.Fatalf("history did not scroll: %+v", l)
	}
	before := layout.TodoOffset
	m.update(tea.MouseWheelMsg{X: x, Y: layout.TodoStart, Button: tea.MouseWheelUp})
	if _, l := sideLayout(m); l.TodoOffset != before-3 {
		t.Fatalf("todo did not scroll: %d -> %d", before, l.TodoOffset)
	}
	_, layout = sideLayout(m)
	m.update(tea.MouseMotionMsg{X: x, Y: layout.TodoStart})
	box, ok := m.sidebarTooltipBox()
	require.Thatf(t, ok && box.plan != nil && box.plan.step == plan[layout.TodoOffset], "no tooltip for the hovered step: %+v", box)
	mustContain(t, m, "pending")
	// The tooltip survives moving the pointer into it.
	m.update(tea.MouseMotionMsg{X: box.x + 2, Y: box.y + 1})
	if b, ok := m.sidebarTooltipBox(); !ok || b.plan == nil {
		t.Fatal("tooltip lost when entering it")
	}
}

func TestSidebarDeleteFromTooltip(t *testing.T) { bothSides(t, testSidebarDeleteFromTooltip) }

func testSidebarDeleteFromTooltip(t *testing.T, right bool) {
	m, d := wideFixture(t)
	m.opts.SidebarRight = right
	focusLive(t, m, d, "a")
	m.recent = []proto.SessionSummary{{File: "/sessions/old.jsonl", Name: "Old talk", Modified: 1}}
	_, layout := sideLayout(m)
	m.update(tea.MouseMotionMsg{X: m.sideX() + 3, Y: layout.HistoryStart})
	box, ok := m.sidebarTooltipBox()
	require.That(t, ok, "no tooltip")
	dx, dy, _ := box.deleteRect()
	m.update(tea.MouseMotionMsg{X: dx + 1, Y: dy})
	mustContain(t, m, "删除")
	drain(t, m, m.update(tea.MouseClickMsg{X: dx + 1, Y: dy, Button: tea.MouseLeft}))
	if p := m.top(); p == nil || !strings.Contains(p.message, "Old talk") {
		t.Fatal("delete did not ask for confirmation")
	}
}

func TestEditorFooterMatchesPiGoui(t *testing.T) {
	m, d := wideFixture(t)
	tb := focusLive(t, m, d, "a")
	tokens, percent := 124200, 12.4
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.Busy = false
		meta.Stats.ContextTokens, meta.Stats.ContextPercent = &tokens, &percent
		meta.Stats.Cost, meta.Stats.HasCost = 3.5, true
		meta.Model = view.ModelInfo{ID: "gpt-6-astra", ContextWindow: 1000000}
		meta.Thinking = "high"
		meta.Git = &view.GitStatus{Branch: "main"}
	})
	footer := func(width int) string { return ansi.Strip(m.inputFooter(tb, width, 0)) }
	wide := footer(86)
	if !strings.HasPrefix(wide, "↵ 发送  ^j 换行") || !strings.HasSuffix(wide, "12.4% 124.2K/1M · main · gpt-6-astra(high)") {
		t.Fatalf("wide footer: %q", wide)
	}
	for _, absent := range []string{"$", "/ 命令", "@ 文件", "shift+enter", "●"} {
		require.Thatf(t, !strings.Contains(wide, absent), "footer contains %q: %q", absent, wide)
	}
	// Narrowing follows pi-goui's budget rules exactly (same code): usage
	// needs room for itself plus 20 cells, the branch for the model, and the
	// model is truncated last.
	for w := 86; w >= 10; w-- {
		if f := footer(w); ansi.StringWidth(f) > w {
			t.Fatalf("width %d overflow: %q", w, f)
		}
	}
	for _, c := range []struct {
		width         int
		usage, branch bool
		model         string
	}{{86, true, true, "gpt-6-astra(high)"}, {62, false, true, "gpt-6-astra(high)"}, {40, false, false, "gpt-6-astra(high)"}, {20, false, false, "gpt…(hi…)"}} {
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
	d.on(proto.MethodFSGit, func(f proto.Frame) (any, *proto.Error) {
		var p proto.FSGitParams
		_ = jsonUnmarshal(f.Params, &p)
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
	if left := time.Until(dl); left < 25*time.Second || left > 31*time.Second {
		t.Fatalf("deadline not corrected for skew: %v", left)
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
	if tb.assistantStats["block"] != "↓6 · 3s" {
		t.Fatalf("%+v", tb.assistantStats)
	}
	mustContain(t, m, "↓6 · 3s", "✓ 1 turn")
}

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

func TestSidebarSettingMovesAndSaves(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	p := openSetting(t, m)
	p.selectValue("sidebar")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.opts.SidebarRight && m.sideX() == m.width-m.lay.sideW, "sidebar not moved right")
	if p, err := config.SidebarPosition(); p != "right" || err != nil {
		t.Fatal(p, err)
	}
	press(t, m, key(tea.KeyEnter))
	if p, _ := config.SidebarPosition(); m.opts.SidebarRight || m.sideX() != 0 || p != "left" {
		t.Fatal("sidebar not moved left")
	}
	noRequest(t, d)
}

// The tooltip's 删除 follows pi-goui: muted, text colour while pointed at,
// never the error colour.
func TestDeleteLabelIsNotRed(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, d := wideFixture(t)
		m.opts.SidebarRight = right
		focusLive(t, m, d, "a")
		m.recent = []proto.SessionSummary{{File: "/sessions/old.jsonl", Name: "Old talk", Modified: 1}}
		_, layout := sideLayout(m)
		m.update(tea.MouseMotionMsg{X: m.sideX() + 3, Y: layout.HistoryStart})
		box, ok := m.sidebarTooltipBox()
		require.That(t, ok, "no tooltip")
		dx, dy, _ := box.deleteRect()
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
