package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// dashboardFixture is a daemon snapshot on the daemon's calendar: the window
// starts Monday 2025-08-25 and ends Thursday 2026-04-30 (index 248).
func dashboardFixture(rev uint64) view.Dashboard {
	hit := 0.25
	w := &view.ActivityWindow{Start: "2025-08-25", TodayIndex: 248, Zone: "Fixture/Zone", Stats: &view.DashboardStats{
		ActivityTotals: &view.ActivityTotals{Sessions: 12, Projects: 3},
		ByWeeks:        make([]view.ActivityTotals, view.ActivityWeeks),
		TodaySessions:  2, TodayTurns: 8, TodayProjects: 2, TodayTools: 3,
		Models:   []view.ActivityCount{{Name: "fixture-model", Count: 3}},
		Projects: []view.ActivityCount{{Name: "/project", Count: 8}},
		Input:    300, Output: 1000, CacheRead: 500, TokenKnown: 15, UsageRecorded: true, CacheHit: &hit,
	}}
	for i := range w.Stats.ByWeeks {
		w.Stats.ByWeeks[i] = view.ActivityTotals{Sessions: 12, Projects: 3}
	}
	w.Counts[w.TodayIndex] = 3
	w.Counts[w.TodayIndex-8] = 1
	return view.Dashboard{Revision: rev, Window: w}
}

func onDashboard(d *fakeDaemon, data func() view.Dashboard) {
	d.on(proto.MethodDashboardSubscribe, func(proto.Frame) (any, *proto.Error) { return data(), nil })
}

func onGit(d *fakeDaemon) {
	d.on(proto.MethodFSGit, func(f proto.Frame) (any, *proto.Error) {
		var p proto.FSGitParams
		_ = json.Unmarshal(f.Params, &p)
		g := &view.GitStatus{Branch: "main"}
		if p.Cwd == "/other" {
			g.Branch = "other-branch"
		}
		if p.WithLines {
			g.ChangedFiles, g.Modified, g.LinesKnown, g.AddedLines, g.DeletedLines = 1, 1, true, 12, 3
		}
		return proto.FSGitResult{Git: g}, nil
	})
}

// sync runs one reconciliation (Update does this after every message).
func syncDashboard(t *testing.T, m *Model) {
	t.Helper()
	drain(t, m, m.ensureDashboard())
}

func TestDashboardSubscribesOnlyWhileShown(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	m.setLanguage(i18n.English) // assertions below use the English copy
	onDashboard(d, func() view.Dashboard { return dashboardFixture(1) })
	onGit(d)
	syncDashboard(t, m)
	expect(t, d, proto.MethodDashboardSubscribe, nil)
	var g proto.FSGitParams
	expect(t, d, proto.MethodFSGit, &g)
	require.Thatf(t, g.WithLines && g.Cwd == "/project", "worktree request %+v", g)
	mustContain(t, m, "A quiet place to work.", "Thursday, April 30", "TODAY", "Turns", "main · 1 changed file", "+12", "fixture-model", "12 sessions · 3 active")
	// Switching the language re-renders the same data in Chinese at once.
	m.setLanguage(i18n.Chinese)
	mustContain(t, m, render.DefaultDashboardWelcomeZh, "◷ 今日", "main · 1 个文件有改动", "fixture-model")
	mustNotContain(t, m, "changed file")
	mustNotContain(t, m, "A quiet place to work.", "TODAY")
	m.setLanguage(i18n.English)
	mustContain(t, m, "A quiet place to work.", "TODAY")
	noQueuedRequest(t, d) // plugin meters come with dashboard.subscribe
	// Already subscribed, worktree fresh: nothing more.
	syncDashboard(t, m)
	noQueuedRequest(t, d)
	// Whole replacements; an older revision never wins.
	next := dashboardFixture(2)
	next.Window.Stats.TodayTurns = 42
	drain(t, m, event(m, proto.EventDashboardChanged, next))
	mustContain(t, m, "42")
	drain(t, m, event(m, proto.EventDashboardChanged, dashboardFixture(1)))
	require.That(t, m.dash.data.Revision == 2, "older revision replaced newer data")
	// Leaving for a conversation unsubscribes; a late event is dropped.
	focusLive(t, m, d, "a")
	mustNotContain(t, m, "TODAY")
	syncDashboard(t, m)
	expect(t, d, proto.MethodDashboardUnsubscribe, nil)
	late := dashboardFixture(9)
	drain(t, m, event(m, proto.EventDashboardChanged, late))
	require.That(t, m.dash.data.Revision == 2, "event after unsubscribe was applied")
	syncDashboard(t, m)
	noQueuedRequest(t, d)
	// Only Home resubscribes, showing cached data at once.
	drain(t, m, m.newDraft())
	mustNotContain(t, m, "TODAY")
	drain(t, m, m.goHome())
	mustContain(t, m, "TODAY", "42")
	syncDashboard(t, m)
	expect(t, d, proto.MethodDashboardSubscribe, nil)
	syncDashboard(t, m)
	noQueuedRequest(t, d)
}

func TestDashboardToggleKeepsOneRequestInFlight(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	onDashboard(d, func() view.Dashboard { return dashboardFixture(1) })
	m.opts.Dashboard = config.DashboardLayout{{ID: "worktree", Hidden: true}}.Normalized()
	sub := m.ensureDashboard() // subscribe requested, response not yet in
	require.That(t, sub != nil && m.dash.inflight, "no subscribe")
	focusLive(t, m, d, "a")
	cmd := m.ensureDashboard()
	require.That(t, cmd == nil, "second dashboard request while one is in flight")
	drain(t, m, sub)
	expect(t, d, proto.MethodDashboardSubscribe, nil)
	syncDashboard(t, m) // now the unsubscribe, strictly after
	expect(t, d, proto.MethodDashboardUnsubscribe, nil)
	require.Thatf(t, !m.dash.active && !m.dash.inflight, "state %+v", m.dash)
}

func TestDashboardWithoutHistoryWidgetsSubscribesPassively(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	m.setLanguage(i18n.English) // assertions below use the English copy
	layout := config.DashboardLayout(nil).Normalized()
	for i := range layout {
		layout[i].Hidden = layout[i].ID != "keyboard-shortcuts"
	}
	m.opts.Dashboard = layout
	onDashboard(d, func() view.Dashboard { return view.Dashboard{Revision: 1} })
	syncDashboard(t, m)
	expectDashboardMode(t, d, true)
	noQueuedRequest(t, d)
	mustContain(t, m, "SHORTCUTS")
	mustNotContain(t, m, "Plugin meters", "PLAN USAGE", "No plan usage available")
	mustNotContain(t, m, "Loading history", "History unavailable")
}

func TestDashboardUnavailableDegradesQuietly(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	m.setLanguage(i18n.English) // assertions below use the English copy
	d.on(proto.MethodDashboardSubscribe, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnavailable, Message: "unavailable"}
	})
	d.on(proto.MethodFSGit, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnavailable, Message: "unavailable"}
	})
	syncDashboard(t, m)
	expect(t, d, proto.MethodDashboardSubscribe, nil)
	expect(t, d, proto.MethodFSGit, nil)
	require.Thatf(t, m.conn != nil && m.toast.text == "", "conn %v toast %q", m.conn != nil, m.toast.text)
	mustContain(t, m, "History unavailable", "Not a worktree", "SHORTCUTS")
	mustNotContain(t, m, "Loading history")
	syncDashboard(t, m)
	expectDashboardMode(t, d, true)
	syncDashboard(t, m)
	noQueuedRequest(t, d) // no retry on this connection
	ok, _ := m.needsTick(time.Now())
	require.That(t, !ok, "an unavailable dashboard animates")
}

func TestDashboardLoadingPulsesUntilData(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	m.setLanguage(i18n.English) // assertions below use the English copy
	loading := true
	onDashboard(d, func() view.Dashboard {
		if loading {
			return view.Dashboard{Revision: 1, Loading: true}
		}
		return dashboardFixture(2)
	})
	syncDashboard(t, m)
	mustContain(t, m, "Loading history…")
	ok, every := m.needsTick(time.Now())
	require.That(t, ok && every == frameEvery, "loading skeleton does not pulse")
	ticking := func() bool { ok, _ := m.needsTick(time.Now()); return ok }
	drain(t, m, event(m, proto.EventDashboardChanged, dashboardFixture(2)))
	mustNotContain(t, m, "Loading history…")
	require.That(t, !ticking(), "idle dashboard ticks")
	// A failed rescan keeps the last window and its numbers, without pulsing.
	failed := dashboardFixture(3)
	failed.Failed = true
	drain(t, m, event(m, proto.EventDashboardChanged, failed))
	mustContain(t, m, "Turns", "12 sessions", "Thursday, April 30")
	require.That(t, !ticking(), "failed dashboard ticks")
	// A same-day cached snapshot (cold start) keeps the daemon's statistics.
	stale := dashboardFixture(4)
	stale.Stale = true
	drain(t, m, event(m, proto.EventDashboardChanged, stale))
	mustContain(t, m, "Turns", "12 sessions", "Thursday, April 30")
	// A snapshot from a previous day: the daemon dropped its statistics.
	yesterday := dashboardFixture(5)
	yesterday.Stale, yesterday.Loading, yesterday.Window.Stats = true, true, nil
	drain(t, m, event(m, proto.EventDashboardChanged, yesterday))
	mustNotContain(t, m, "Turns", "12 sessions", "Thursday, April 30")
	mustContain(t, m, "Loading history…")
	// The same, but the rescan failed: unavailable, never an endless load.
	yesterday.Revision, yesterday.Loading, yesterday.Failed = 6, false, true
	drain(t, m, event(m, proto.EventDashboardChanged, yesterday))
	mustNotContain(t, m, "Turns", "Loading history")
	mustContain(t, m, "History unavailable")
	require.That(t, !ticking(), "failed stale dashboard ticks")
}

// Without a connection and without data the dashboard says so and does not
// animate; cached data stays visible.
func TestDashboardDisconnectedIsNotLoading(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	m.setLanguage(i18n.English) // assertions below use the English copy
	onDashboard(d, func() view.Dashboard { return view.Dashboard{Revision: 1, Loading: true} })
	syncDashboard(t, m)
	mustContain(t, m, "Loading history…")
	m.retry = time.Hour
	m.update(wireMsg{gen: m.generation, closed: true})
	require.That(t, m.conn == nil, "still connected")
	mustContain(t, m, "Daemon disconnected")
	mustNotContain(t, m, "Loading history")
	require.That(t, !m.dashboardPulsing(), "disconnected dashboard pulses")
}

func TestDashboardReconnectResubscribesAndNewDaemonClears(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	m.setLanguage(i18n.English) // assertions below use the English copy
	// No live sessions: the view stays on Home after reconnecting.
	d.on(proto.MethodSessionsLive, liveRows())
	rev := uint64(5)
	onDashboard(d, func() view.Dashboard { return dashboardFixture(rev) })
	syncDashboard(t, m)
	expect(t, d, proto.MethodDashboardSubscribe, nil)
	require.That(t, m.dash.data.Revision == 5, "no data")
	reconnect := func(edit func(*retryMsg)) {
		m.retry = time.Millisecond
		retry := m.update(wireMsg{gen: m.generation, closed: true})
		require.That(t, m.dash.data != nil, "disconnect dropped the cached dashboard")
		mustContain(t, m, "TODAY") // still shown, from the cache
		msg := retry().(retryMsg)
		if edit != nil {
			edit(&msg)
		}
		drain(t, m, m.update(msg))
	}
	// Same daemon: subscribe again on the new connection.
	rev = 6
	reconnect(nil)
	syncDashboard(t, m)
	expect(t, d, proto.MethodDashboardSubscribe, nil)
	require.That(t, m.dash.data.Revision == 6, "resubscribe did not refresh")
	// Another daemon (restart): revisions start over, old data goes.
	rev = 1
	reconnect(func(v *retryMsg) { v.info.StartedAt = 2 })
	require.That(t, m.dash.data == nil, "another daemon's dashboard kept")
	syncDashboard(t, m)
	expect(t, d, proto.MethodDashboardSubscribe, nil)
	require.That(t, m.dash.data != nil && m.dash.data.Revision == 1, "new daemon's revision 1 rejected")
}

func TestDashboardWorktreeFollowsTheProject(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	m.setLanguage(i18n.English) // assertions below use the English copy
	onDashboard(d, func() view.Dashboard { return dashboardFixture(1) })
	onGit(d)
	syncDashboard(t, m)
	expect(t, d, proto.MethodFSGit, nil)
	mustContain(t, m, "main · 1 changed file")
	// Within five seconds nothing is re-read.
	syncDashboard(t, m)
	noQueuedRequest(t, d)
	// Another project: no stale branch, then its own.
	stale := request{method: proto.MethodFSGit, action: actDashGit, cwd: "/project", version: m.dash.gitVersion}
	m.cur.cwd = "/other"
	cmd := m.ensureDashboard()
	mustContain(t, m, "Checking Git…")
	mustNotContain(t, m, "main · 1 changed file")
	m.worktreeReady(stale, &view.GitStatus{Branch: "stale"})
	mustNotContain(t, m, "stale")
	drain(t, m, cmd)
	var g proto.FSGitParams
	expect(t, d, proto.MethodFSGit, &g)
	require.That(t, g.Cwd == "/other", g)
	mustContain(t, m, "other-branch · 1 changed file")
	// After the throttle it refreshes.
	m.dash.gitChecked = time.Now().Add(-worktreeEvery)
	syncDashboard(t, m)
	expect(t, d, proto.MethodFSGit, nil)
}

func TestDashboardDisappearsWithContentAndScrolls(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	m.setLanguage(i18n.English) // assertions below use the English copy
	onDashboard(d, func() view.Dashboard { return dashboardFixture(1) })
	m.update(tea.WindowSizeMsg{Width: 100, Height: 18})
	syncDashboard(t, m)
	tb := m.cur
	mustContain(t, m, "TODAY")
	// Scrolling moves the dashboard, never a transcript.
	screen(m)
	require.That(t, m.dash.doc.LineCount() > m.lay.bodyHeight, "fixture fits; cannot test scrolling")
	m.wheel(tea.Mouse{X: m.lay.mainX + 5, Y: 2, Button: tea.MouseWheelDown})
	screen(m)
	require.That(t, tb.dashOffset != 0, "wheel did not scroll the dashboard")
	press(t, m, key(tea.KeyEnd, tea.ModCtrl))
	screen(m)
	require.Thatf(t, tb.dashOffset == m.dash.doc.LineCount()-m.lay.bodyHeight, "bottom: %d", tb.dashOffset)
	press(t, m, key(tea.KeyHome, tea.ModCtrl))
	require.That(t, tb.dashOffset == 0 && m.lay.latest.w == 0, "top or latest button")
	typeText(t, m, "draft text")
	mustNotContain(t, m, "TODAY")
	// A pending echo (just sent) replaces the blank draft.
	tb.echo = &echo{text: "hello"}
	tb.dirty = true
	mustNotContain(t, m, "TODAY")
	mustContain(t, m, "hello")
}

func TestDashboardHeatmapHover(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	m.update(tea.WindowSizeMsg{Width: 140, Height: 40})
	onDashboard(d, func() view.Dashboard { return dashboardFixture(1) })
	syncDashboard(t, m)
	screen(m)
	// Find today's tile (3 turns) in the laid-out document.
	tb := m.cur
	hx, hy := -1, -1
	for y := 0; y < m.lay.bodyHeight && hx < 0; y++ {
		for x := 0; x < m.lay.mainW; x++ {
			if c, ok := m.dash.doc.ActivityAt(tb.dashOffset+y, x); ok && c.Count == 3 {
				hx, hy = x, y+m.lay.bodyTop
				break
			}
		}
	}
	require.That(t, hx >= 0, "today's tile not found")
	sx := hx + m.lay.mainX
	m.update(tea.MouseMotionMsg{X: sx, Y: hy})
	// The daemon's calendar day, not the client's.
	mustContain(t, m, "2026-04-30", "3 turns")
	got := m.pointerShapeAt(sx, hy)
	require.Thatf(t, got == pointerHand, "pointer on a tile: %q", got)
	got = m.pointerShapeAt(sx+1, hy)
	require.Thatf(t, got == pointerText, "pointer on a gutter: %q", got)
	// Its neighbour a week earlier has its own date.
	m.update(tea.MouseMotionMsg{X: sx - 2, Y: hy})
	mustContain(t, m, "2026-04-23", "0 turns")
	// A popup owns the pointer: no tooltip, no tile target.
	drain(t, m, m.openHelp())
	m.update(tea.MouseMotionMsg{X: sx, Y: hy})
	mustNotContain(t, m, "3 turns")
	_, ok := m.activityHoverAt(tb, hx, hy)
	require.That(t, !ok, "tile target under a popup")
	m.modals = nil
	for _, s := range [][2]int{{40, 12}, {80, 24}, {140, 40}} {
		checkGeometry(t, m, s[0], s[1])
	}
}

func enterDashboardPage(t *testing.T, m *Model) *popup {
	t.Helper()
	drain(t, m, m.openSettings("dashboard"))
	p := m.top()
	require.That(t, m.top() == p && p.tag == "setting" && p.settings.group == "dashboard", "Dashboard opened outside settings")
	return p
}

func TestDashboardSettingsSaveToTuiJSON(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	onDashboard(d, func() view.Dashboard { return dashboardFixture(1) })
	dir := m.opts.StateDir
	path := filepath.Join(dir, "tui.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"theme":"gradient-classic","linkClick":"copy","keybindings":{"app.session.new":"ctrl+n"},"custom":1}`), 0600))
	syncDashboard(t, m)
	expectDashboardMode(t, d, false)
	expect(t, d, proto.MethodFSGit, nil)
	p := enterDashboardPage(t, m)
	require.Thatf(t, p != nil && p.tag == "setting" && len(p.options) == 11 && p.options[0].label == "[✓] 活动", "settings %+v", p)
	// Space hides Activity; "[" moves Today up, "]" down.
	press(t, m, key(' '))
	require.That(t, p.options[0].label == "[ ] 活动" && m.top() == p, p.options[0])
	press(t, m, key(tea.KeyDown), key('['), key(']'), key('['))
	draft := p.stash.(*dashboardPage)
	require.Thatf(t, draft.layout[0].ID == "today" && draft.layout[1].ID == "activity" && draft.layout[1].Hidden, "draft layout %+v", draft.layout)
	layout, welcome := m.stateStore().ReadPreferences().DashboardPrefs()
	require.That(t, layout[0].ID == "activity" && !layout[0].Hidden && welcome == nil && !m.opts.Dashboard.Normalized()[0].Hidden, "layout applied before confirmation")
	var prefs map[string]json.RawMessage
	data, _ := os.ReadFile(path)
	require.Thatf(t, json.Unmarshal(data, &prefs) == nil && string(prefs["linkClick"]) == `"copy"` && string(prefs["custom"]) == "1" && prefs["keybindings"] != nil && string(prefs["theme"]) == `"gradient-classic"`, "other preferences lost: %s", data)
	// The welcome message: blank hides the heading.
	p.selectValue(dashboardWelcomeID)
	press(t, m, key(tea.KeyEnter))
	ed := m.top()
	require.Thatf(t, ed != nil && ed.kind == kindEditor && ed.edit.Value() == render.DefaultDashboardWelcomeZh, "welcome editor %+v", ed)
	ed.edit.SetValue("  \n ")
	press(t, m, key('s', tea.ModCtrl))
	require.That(t, m.top() == p, "settings list not restored under the editor")
	_, welcome = m.stateStore().ReadPreferences().DashboardPrefs()
	require.That(t, welcome == nil && m.opts.DashboardWelcome == nil && draft.welcome != nil && *draft.welcome == "", "welcome edit did not stay in draft")
	press(t, m, key('s', tea.ModCtrl))
	layout, w := m.stateStore().ReadPreferences().DashboardPrefs()
	require.Thatf(t, w != nil && *w == "" && layout[0].ID == "today" && layout[1].Hidden && m.opts.Dashboard[1].Hidden && m.top() == p && p.stash == draft, "save %+v %v", layout, w)
	m.modals = nil
	mustNotContain(t, m, "■ 活动")
	mustNotContain(t, m, render.DefaultDashboardWelcomeZh, "A quiet place to work.")
	// Restore defaults keeps the welcome text.
	p = enterDashboardPage(t, m)
	p.selectValue(dashboardRestoreID)
	press(t, m, key(tea.KeyEnter))
	p.selectValue(dashboardApplyID)
	press(t, m, key(tea.KeyEnter))
	layout, welcome = m.stateStore().ReadPreferences().DashboardPrefs()
	require.Thatf(t, layout[0].ID == "activity" && !layout[0].Hidden && welcome != nil && *welcome == "", "restore %+v %v", layout, welcome)
	// Hiding the history widgets switches to passive mode only on apply.
	p = enterDashboardPage(t, m)
	for _, widget := range m.opts.Dashboard.Normalized() {
		if widget.ID != "worktree" {
			p.selectValue(widget.ID)
			press(t, m, key(' '))
		}
	}
	cmd := m.ensureDashboard()
	require.That(t, cmd == nil, "layout preview requested a subscription change")
	press(t, m, key('s', tea.ModCtrl))
	syncDashboard(t, m)
	expectDashboardMode(t, d, true)
	noQueuedRequest(t, d)
}

func TestDashboardPagePreviewCancelAndRetry(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	onDashboard(d, func() view.Dashboard { return dashboardFixture(1) })
	syncDashboard(t, m)
	path := filepath.Join(m.opts.StateDir, "tui.json")
	original := []byte(`{"custom":1}`)
	require.NoError(t, os.WriteFile(path, original, 0600))
	p := enterDashboardPage(t, m)
	rows, g := m.renderPopup(p, 100, 30)
	require.That(t, g.optionRight != 0 && strings.Contains(ansi.Strip(strings.Join(rows, "\n")), "布局预览"), "missing preview")
	drain(t, m, m.popupClick(p, g, g.optionRight+2, g.optionY))
	require.That(t, !p.stash.(*dashboardPage).layout[0].Hidden, "clicking preview toggled widget")
	drain(t, m, m.popupClick(p, g, g.optionLeft, g.optionY))
	require.That(t, p.stash.(*dashboardPage).layout[0].Hidden, "clicking row did not toggle")
	rows, _ = m.renderPopup(p, 100, 30)
	preview := ansi.Cut(ansi.Strip(rows[g.optionY+2]), g.optionRight, g.w)
	require.Thatf(t, strings.Contains(preview, "今日") && !strings.Contains(preview, "活动"), "preview not updated: %q", preview)
	p.selectValue(dashboardWelcomeID)
	press(t, m, key(tea.KeyEnter))
	m.top().edit.SetValue("discard")
	press(t, m, key(tea.KeyEscape))
	require.That(t, m.top() == p && p.stash.(*dashboardPage).welcome == nil, "welcome cancel lost draft")
	press(t, m, key(tea.KeyEscape))
	data, _ := os.ReadFile(path)
	require.That(t, string(data) == string(original) && !m.opts.Dashboard.Normalized()[0].Hidden && m.top() == nil, "cancel changed preferences")
	p = enterDashboardPage(t, m)
	press(t, m, key(' '))
	require.NoError(t, os.WriteFile(path, []byte("broken"), 0600))
	press(t, m, key('s', tea.ModCtrl))
	data, _ = os.ReadFile(path)
	require.That(t, string(data) == "broken" && m.top() == p && p.stash.(*dashboardPage).layout[0].Hidden && !m.opts.Dashboard.Normalized()[0].Hidden, "failed save applied or dropped draft")
	require.NoError(t, os.WriteFile(path, original, 0600))
	press(t, m, key('s', tea.ModCtrl))
	layout, w := m.stateStore().ReadPreferences().DashboardPrefs()
	data, _ = os.ReadFile(path)
	require.That(t, layout[0].Hidden && w == nil && strings.Contains(string(data), `"custom": 1`), "retry did not preserve default welcome and unrelated prefs")
}

func TestDashboardLayoutNeverOverflows(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	onDashboard(d, func() view.Dashboard {
		data := dashboardFixture(1)
		data.PluginMeters = []view.PluginMeterCard{{ID: "plugin", Title: "Progress", Meters: fixtureFooter().Meters}}
		return data
	})
	onGit(d)
	drain(t, m, m.bootstrap())
	m.setInfo(proto.DaemonInfo{PluginWidgets: []proto.PluginWidget{{Kind: "meter", ID: "plugin", Title: "Progress"}}})
	syncDashboard(t, m)
	sizes := [][2]int{{1, 1}, {20, 7}, {40, 12}, {80, 24}, {140, 40}}
	stress := os.Getenv("MOGU_STRESS") == "1"
	for _, s := range sizes {
		checkGeometry(t, m, s[0], s[1])
		var previous string
		checkHover := func(x, y int) {
			m.update(tea.MouseMotionMsg{X: x, Y: y})
			frame := m.View().Content
			if (x != 0 || y != 0) && frame == previous {
				return
			}
			previous = frame
			rows := strings.Split(ansi.Strip(frame), "\n")
			require.Thatf(t, len(rows) == s[1], "%v rows", s)
			for _, r := range rows {
				require.Thatf(t, ansi.StringWidth(r) <= s[0], "%v hover at %d,%d: %q", s, x, y, r)
			}
		}
		if stress {
			for y := 0; y < s[1]; y += 3 {
				for x := 0; x < s[0]; x += 2 {
					checkHover(x, y)
				}
			}
			checkHover(s[0]-1, s[1]-1)
			continue
		}
		// Probe corners, out-of-bounds, and representative card/meter/button centers.
		probes := [][2]int{
			{0, 0}, {s[0] - 1, 0}, {0, s[1] - 1}, {s[0] - 1, s[1] - 1},
			{s[0] / 2, s[1] / 2}, {s[0] / 4, s[1] / 4}, {3 * s[0] / 4, s[1] / 4},
			{s[0] / 4, 3 * s[1] / 4}, {3 * s[0] / 4, 3 * s[1] / 4},
			{s[0], s[1]}, {-1, -1},
		}
		for _, meter := range m.dash.doc.Meters {
			probes = append(probes, [2]int{m.lay.mainX + meter.X + meter.Width/2, m.lay.bodyTop + meter.Y + meter.Height/2 - m.cur.dashOffset})
		}
		for _, btn := range m.lay.pluginButtons {
			probes = append(probes, [2]int{btn.X + btn.Width/2, btn.Y})
		}
		for _, pt := range probes {
			checkHover(pt[0], pt[1])
		}
	}
	enterDashboardPage(t, m)
	for _, s := range sizes {
		checkGeometry(t, m, s[0], s[1])
	}
	m.modals = nil
}

func TestDashboardPulsingAndDocCache(t *testing.T) {
	t.Parallel()
	m, _ := wideFixture(t)
	m.dash.active = true
	checkPulsing := func(label string) {
		t.Helper()
		want := m.dashboardVisible() && m.opts.Dashboard.Enabled("activity") && m.dashboardModel(m.cur).ActivityLoading
		require.Thatf(t, m.dashboardPulsing() == want, "%s: dashboardPulsing=%v want %v", label, m.dashboardPulsing(), want)
	}
	checkPulsing("initial-loading")
	data := dashboardFixture(1)
	m.dash.data = &data
	checkPulsing("loaded")
	data.Loading, data.Window = true, nil
	checkPulsing("loading-no-window")
	data.Failed = true
	checkPulsing("failed")
	data.Failed, data.Loading = false, true
	m.dash.off = true
	checkPulsing("off")
	m.dash.off = false
	data = dashboardFixture(1)
	m.dash.data = &data
	checkPulsing("restored")

	// dashboardDoc renders consistently for unchanged inputs and reflects welcome changes immediately.
	doc1 := m.dashboardDoc(m.cur, 100, 30)
	doc2 := m.dashboardDoc(m.cur, 100, 30)
	require.That(t, len(doc1.Rows) > 0 && doc1.Text() == doc2.Text(), "unchanged dashboardDoc output differed")
	welcome := "Custom Welcome"
	m.opts.DashboardWelcome = &welcome
	doc3 := m.dashboardDoc(m.cur, 100, 30)
	require.That(t, strings.Contains(doc3.Text(), "Custom Welcome") && doc3.Text() != doc1.Text(), "welcome change not reflected in dashboard")
}
