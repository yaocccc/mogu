package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// Enable plan display and expand the list.
func enableTodos(m *Model) {
	m.cur.todosExpanded = true
	if !slices.Contains(m.info.Features, proto.FeaturePlugins) {
		m.info.Features = append(slices.Clone(m.info.Features), proto.FeaturePlugins)
	}
	m.info.PlanPlacement = "sidebar"
}

func TestPlanHiddenWithoutPlugin(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.Plan = []view.PlanStep{{ID: "a", Goal: "alpha goal", Status: "in_progress"}}
		meta.Status, meta.Busy, meta.Working = proto.StatusIdle, false, view.Working{}
	})
	enableTodos(m)
	mustContain(t, m, "○ 1. alpha goal")
	ok, _ := m.needsTick(time.Now())
	require.That(t, m.lay.plan.active && ok, "plugin did not enable the animated list")
	check := func() {
		t.Helper()
		mustNotContain(t, m, "TODOS", "alpha goal")
		ok, _ := m.needsTick(time.Now())
		require.That(t, !m.lay.plan.active && !ok, "hidden plan kept its hit area or animation")
	}
	m.setInfo(proto.DaemonInfo{PlanPlacement: "sidebar"}) // older daemon
	check()
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}}) // no plugin
	check()
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PlanPlacement: "future"})
	check()
	noRequest(t, d)
}

func TestPluginPlanPlacement(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, d := wideFixture(t)
		m.opts.SidebarRight = right
		focusLive(t, m, d, "a")
		patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
			meta.Plan = []view.PlanStep{{ID: "a", Goal: "alpha goal", Status: "pending"}}
		})
		// The current chat gates visibility. Both legacy placements resolve to
		// the same single row directly above the working line.
		check := func(visible bool) {
			t.Helper()
			text := screen(m)
			g := m.lay.plan
			require.That(t, g.active == visible && !strings.Contains(text, "alpha goal"), text)
			if !visible {
				require.That(t, !strings.Contains(text, "TODOS"), text)
				return
			}
			require.That(t, strings.Count(text, "TODOS 0/1") == 1 && g.x == 1 && g.w == m.lay.mainW-2 && g.y == m.lay.editorTop-2 && g.h == 1, g, text)
			row := strings.Split(text, "\n")[g.y]
			x := m.lay.mainX + g.x
			require.That(t, strings.Contains(ansi.Cut(row, x, x+g.w), "TODOS 0/1"), row)
		}
		change := func(s string) {
			drain(t, m, event(m, proto.EventPluginPlanChanged, proto.PluginPlan{Placement: s}))
		}
		// The browsed daemon can disagree with the active chat in either direction.
		info := proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PlanPlacement: "floating"}
		m.workspace = &daemonScope{key: "other", info: info}
		m.setInfo(proto.DaemonInfo{PlanPlacement: "floating"})
		check(false) // not advertised
		change("sidebar")
		require.That(t, m.info.PlanPlacement == "floating", "unsupported event accepted")
		m.setInfo(info)
		check(true)
		for _, p := range []string{"sidebar", "future", "", "floating"} {
			change(p)
			check(p == "sidebar" || p == "floating")
		}
		m.workspace.info.PlanPlacement = ""
		change("sidebar")
		check(true) // the browsed daemon cannot hide the plan either
		m.workspace = nil
		frame := proto.Frame{Event: proto.EventPluginPlanChanged, Data: raw(proto.PluginPlan{})}
		m.update(wireMsg{gen: m.generation + 1, Message: client.Message{Frame: frame}})
		check(true) // late frame from another connection
		m.setInfo(proto.DaemonInfo{Features: info.Features})
		check(false) // reconnect without the plugin
		noRequest(t, d)
	})
}

func TestPlanFollowsSessionAndExpiry(t *testing.T) {
	m, d := wideFixture(t)
	m.sideHidden = true
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PlanPlacement: "floating"})
	a := focusLive(t, m, d, "a")
	a.todosExpanded = true
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.Plan = []view.PlanStep{{ID: "one", Goal: "alpha goal", Status: "in_progress"}}
		meta.Status, meta.Busy = proto.StatusIdle, false
	})
	// The running step appears only in the list, not in the expanded title.
	// The only step runs: 1/1 is its position, still not the completed summary.
	mustContain(t, m, "⌄ TODOS 1/1", "○ 1. alpha goal")
	mustNotContain(t, m, "TODOS 1/1 alpha goal", "全部完成")
	a.planKey = "" // resync: an in-progress plan schedules no expiry
	require.That(t, a.syncPlan(true) == nil)
	mustContain(t, m, "⌄ TODOS 1/1", "○ 1. alpha goal")
	ok, every := m.needsTick(time.Now())
	require.That(t, m.lay.sideW == 0 && ok && every == frameEvery, "animation stopped with sidebar hidden")
	b := focusLive(t, m, d, "b")
	mustNotContain(t, m, "TODOS", "alpha goal")
	// Disclosure is per tab: B starts collapsed, A stays expanded.
	patchMeta(t, m, "b", func(meta *proto.SessionMeta) {
		meta.Plan = []view.PlanStep{{ID: "two", Goal: "beta goal", Status: "in_progress"}}
	})
	mustContain(t, m, "› TODOS 1/1 beta goal")
	mustNotContain(t, m, "○ 1. beta goal")
	require.That(t, !b.todosExpanded && a.todosExpanded)
	drain(t, m, m.activate(a))
	mustContain(t, m, "⌄ TODOS 1/1", "○ 1. alpha goal")
	drain(t, m, m.activate(b))
	mustContain(t, m, "› TODOS 1/1 beta goal")
	b.snapshot.Meta.Plan = []view.PlanStep{{ID: "two", Goal: "beta goal", Status: "completed"}}
	require.That(t, b.syncPlan(true) != nil)
	gen := b.planGen
	mustContain(t, m, "✓ 1/1 全部完成")
	mustNotContain(t, m, "TODOS", "beta goal", "alpha goal")
	require.That(t, m.lay.plan.h == 1 && !b.todosExpanded && a.todosExpanded)
	// Leaving during the summary and coming back: the plan is already done
	// on entry, so it stays hidden and the old tick is void.
	drain(t, m, m.activate(a))
	mustContain(t, m, "alpha goal")
	drain(t, m, m.activate(b))
	mustNotContain(t, m, "beta goal", "TODOS", "全部完成")
	require.That(t, b.syncPlan(true) == nil && b.planGen > gen && !m.lay.plan.active)
	m.update(planExpired{tab: b.id, gen: gen})
	mustNotContain(t, m, "beta goal", "TODOS", "全部完成")
	// A plan that completes in the background is not shown on entry either.
	drain(t, m, m.activate(a))
	mustContain(t, m, "alpha goal")
	patchMeta(t, m, "b", func(meta *proto.SessionMeta) {
		meta.Plan = []view.PlanStep{{ID: "three", Goal: "gamma goal", Status: "in_progress"}}
	})
	patchMeta(t, m, "b", func(meta *proto.SessionMeta) {
		meta.Plan = []view.PlanStep{{ID: "three", Goal: "gamma goal", Status: "completed"}}
	})
	drain(t, m, m.activate(b))
	mustNotContain(t, m, "gamma goal", "TODOS", "全部完成")
	drain(t, m, m.activate(a))
	mustContain(t, m, "alpha goal")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.Plan = nil })
	mustNotContain(t, m, "alpha goal", "TODOS")
}

func TestTodosStayAtBottomAcrossSidebarChanges(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, d := wideFixture(t)
		m.opts.SidebarRight = right
		tb := focusLive(t, m, d, "a")
		m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PlanPlacement: "floating"})
		tb.snapshot.Meta.Plan = []view.PlanStep{{Goal: "完成", Status: "completed"}, {Goal: "稍后", Status: "pending"}, {Goal: "当前", Status: "in_progress"}}
		// Only the collapsed header includes the in-progress step, numbered by
		// its place in the plan (3), not by the completed count plus one.
		mustContain(t, m, "› TODOS 3/3 当前")
		mustNotContain(t, m, "○ 3. 当前", "稍后", "TODOS 1/3", "TODOS 2/3", "· 当前")
		require.That(t, !m.cur.todosExpanded && m.lay.plan.h == 1 && m.lay.plan.y == m.lay.bodyHeight)
		press(t, m, key('t', tea.ModAlt))
		mustContain(t, m, "⌄ TODOS 3/3", "✓ 1. 完成", "○ 2. 稍后", "○ 3. 当前")
		mustNotContain(t, m, "TODOS 3/3 当前")
		check := func() {
			t.Helper()
			text := screen(m)
			g := m.lay.plan
			require.That(t, strings.Count(text, "TODOS 3/3") == 1 && strings.Count(text, "当前") == 1, text)
			require.That(t, m.cur.todosExpanded && g.y == m.lay.bodyHeight && g.h == 4 && g.y+g.h == m.lay.editorTop-1, g)
		}
		check()
		for range 2 {
			press(t, m, key('s', tea.ModAlt))
			check()
		}
		for _, size := range [][2]int{{95, 35}, {120, 19}, {120, 36}} {
			checkGeometry(t, m, size[0], size[1])
			check()
		}
		g := m.lay.plan
		m.click(tea.Mouse{X: m.lay.mainX + g.x + g.w - 1, Y: g.y, Button: tea.MouseLeft})
		mustContain(t, m, "› TODOS 3/3 当前")
		mustNotContain(t, m, "○ 2. 稍后")
	})
}

func TestTodosFollowCurrentStep(t *testing.T) {
	m, d := wideFixture(t)
	tb := focusLive(t, m, d, "a")
	enableTodos(m)
	plan := make([]view.PlanStep, 12)
	for i := range plan {
		plan[i] = view.PlanStep{ID: fmt.Sprint(i), Goal: fmt.Sprintf("目标 %d", i+1), Status: "pending"}
		if i < 6 {
			plan[i].Status = "completed"
		}
	}
	plan[6].Status = "in_progress"
	tb.snapshot.Meta.Plan = plan
	rows := rowsOf(m)
	first := m.lay.plan.y + 1
	require.That(t, m.lay.plan.h == 6)
	require.That(t, tb.todoScroll == 4 && strings.Contains(rows[first-1], "⌄ TODOS 7/12") && strings.Contains(rows[first+2], "○ 7. 目标 7"), rows)
	press(t, m, key('k', tea.ModAlt))
	// A redraw and a new snapshot of the same step preserve manual scroll.
	tb.snapshot.Meta.Plan = slices.Clone(plan)
	m.frame++
	screen(m)
	require.That(t, tb.todoScroll == 3, tb.todoScroll)
	press(t, m, key('t', tea.ModAlt))
	mustContain(t, m, "› TODOS 7/12 目标 7")
	press(t, m, key('t', tea.ModAlt))
	screen(m)
	require.That(t, tb.todoScroll == 4, tb.todoScroll)
	tb.snapshot.Meta.Plan[6].Status = "completed"
	tb.snapshot.Meta.Plan[7].Status = "in_progress"
	rows = rowsOf(m)
	require.That(t, tb.todoScroll == 5 && strings.Contains(rows[first+2], "○ 8. 目标 8"), rows)
}

func TestTodosBottomScrollAndResize(t *testing.T) {
	m, tb := inspectorFixture(t, 88, 28, true, view.Item{ID: "long", Role: "assistant", Text: strings.Repeat("hello\n\n", 100)})
	tb.follow = true
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PlanPlacement: "sidebar"})
	screen(m)
	body, editorTop := m.lay.bodyHeight, m.lay.editorTop
	tb.snapshot.Meta.Plan = []view.PlanStep{{Goal: "下一项", Status: "pending"}, {Goal: strings.Repeat("中文任务", 200), Status: "pending"}}
	mustContain(t, m, "TODOS 0/2")
	mustNotContain(t, m, "下一项", "todos 0/2") // no pending fallback
	require.That(t, m.lay.bodyHeight == body-1 && m.lay.plan.x == 1 && m.lay.plan.y == m.lay.editorTop-1-m.lay.plan.h)
	// The header starts in the status line's column and uses the theme accent.
	tb.creating = true // any non-empty status line: "1 turn · 0s"
	raw := strings.Split(m.View().Content, "\n")
	tb.creating = false
	title, status := ansi.Strip(raw[m.lay.plan.y]), ansi.Strip(raw[m.lay.editorTop-1])
	lead := func(s string) int { return ansi.StringWidth(s) - ansi.StringWidth(strings.TrimLeft(s, " ")) }
	require.That(t, strings.TrimSpace(status) != "" && lead(title) == lead(status) && strings.TrimSpace(title) == "› TODOS 0/2", title, status)
	require.That(t, strings.Contains(raw[m.lay.plan.y], paint("TODOS", m.opts.Theme.Accent)+" "+paint("0/2", m.opts.Theme.Text)), raw[m.lay.plan.y])
	clickTitle := func() {
		g := m.lay.plan
		m.click(tea.Mouse{X: m.lay.mainX + g.x + g.w - 1, Y: g.y, Button: tea.MouseLeft})
		screen(m)
		require.That(t, editorTop == m.lay.editorTop && m.lay.plan.h+m.lay.bodyHeight == body)
	}
	clickTitle()
	require.That(t, m.cur.todosExpanded && tb.follow && tb.offset == tb.transcriptLines()-m.lay.bodyHeight)
	// Even very long CJK goals occupy a single row.
	require.That(t, m.lay.plan.h == 3 && m.lay.todoMax == 0)
	long := strings.TrimSpace(rowsOf(m)[m.lay.plan.y+2])
	require.That(t, strings.HasPrefix(long, "○ 2. 中文任务") && strings.HasSuffix(long, "…") && ansi.StringWidth(long) <= m.lay.plan.w, long)
	for i := range 5 {
		tb.snapshot.Meta.Plan = append(tb.snapshot.Meta.Plan, view.PlanStep{Goal: fmt.Sprintf("更多%d", i), Status: "pending"})
	}
	screen(m)
	require.That(t, m.lay.plan.h == 6 && m.lay.todoMax == 2)
	m.scroll(-21)
	screen(m)
	offset := tb.offset
	press(t, m, key('j', tea.ModAlt))
	require.That(t, tb.todoScroll == 1 && !tb.follow && tb.offset == offset)
	press(t, m, key('k', tea.ModAlt))
	require.That(t, tb.todoScroll == 0)
	clickTitle()
	require.That(t, tb.offset == offset && !tb.follow && !m.cur.todosExpanded)
	tb.snapshot.Meta.Plan[0].Status = "completed"
	mustContain(t, m, "TODOS 1/7")
	clickTitle()
	require.That(t, tb.offset == offset && !tb.follow)
	for _, size := range [][2]int{{37, 18}, {48, 12}, {12, 9}, {8, 5}, {88, 28}} {
		checkGeometry(t, m, size[0], size[1])
		require.That(t, m.cur.todosExpanded && m.lay.plan.y+m.lay.plan.h <= m.lay.editorTop, size, m.lay.plan)
	}
	tb.snapshot.Meta.Plan = nil
	mustNotContain(t, m, "TODOS")
	require.That(t, m.lay.bodyHeight == body && !m.lay.plan.active && editorTop == m.lay.editorTop)
}

func TestCompletedTodosHideAfterExpiry(t *testing.T) {
	m, tb := inspectorFixture(t, 88, 28, true, view.Item{ID: "long", Role: "assistant", Text: strings.Repeat("hello\n\n", 100)})
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PlanPlacement: "sidebar"})
	screen(m)
	body := m.lay.bodyHeight
	m.cur.todosExpanded = true
	done := []view.PlanStep{{ID: "1", Goal: "第一步", Status: "completed"}, {ID: "2", Goal: "第二步", Status: "completed"}}
	// Only a completion watched live gets the summary.
	tb.snapshot.Meta.Plan = []view.PlanStep{done[0], {ID: "2", Goal: "第二步", Status: "in_progress"}}
	require.That(t, tb.syncPlan(true) == nil)
	tb.snapshot.Meta.Plan = done
	require.That(t, tb.syncPlan(true) != nil)
	gen := tb.planGen
	mustContain(t, m, "✓ 2/2 全部完成")
	mustNotContain(t, m, "TODOS", "第二步")
	require.That(t, m.lay.bodyHeight == body-1 && m.lay.plan.h == 1 && m.cur.todosExpanded)
	// Inspecting the finished list does not change the next plan's preference.
	press(t, m, key('t', tea.ModAlt))
	mustContain(t, m, "TODOS 2/2", "✓ 2. 第二步")
	press(t, m, key('t', tea.ModAlt))
	mustContain(t, m, "✓ 2/2 全部完成")
	// An unrelated refresh with the same steps keeps the running timer.
	tb.snapshot.Meta.Plan = slices.Clone(done)
	require.That(t, tb.syncPlan(true) == nil && tb.planGen == gen)
	// Changing the legacy plugin value can't move the panel or restart its timer.
	m.info.PlanPlacement = "floating"
	mustContain(t, m, "✓ 2/2 全部完成")
	require.That(t, tb.syncPlan(true) == nil && tb.planGen == gen && m.lay.plan.y == m.lay.editorTop-2)
	m.update(planExpired{tab: tb.id, gen: gen - 1}) // a tick for an older plan
	mustContain(t, m, "✓ 2/2 全部完成")
	m.update(planExpired{tab: tb.id, gen: gen})
	mustNotContain(t, m, "TODOS", "第二步", "全部完成")
	require.That(t, !m.lay.plan.active && m.lay.bodyHeight == body && m.cur.todosExpanded)
	m.info.PlanPlacement = "sidebar"
	mustNotContain(t, m, "TODOS", "全部完成")
	// A new step shows the plan again, still expanded; the old tick is void.
	tb.snapshot.Meta.Plan = append(slices.Clone(done), view.PlanStep{ID: "3", Goal: "第三步", Status: "pending"})
	require.That(t, tb.syncPlan(true) == nil && tb.planGen == gen+1)
	m.update(planExpired{tab: tb.id, gen: gen})
	mustContain(t, m, "TODOS 2/3", "○ 3. 第三步")
	require.That(t, m.cur.todosExpanded && m.lay.plan.active)
}

func TestTodosViewportWheelAndHitArea(t *testing.T) {
	m, tb := inspectorFixture(t, 80, 28, false, writeTool(),
		view.Item{ID: "long", Role: "assistant", Text: strings.Repeat("message\n\n", 30)})
	for i := range 10 {
		tb.snapshot.Meta.Plan = append(tb.snapshot.Meta.Plan, view.PlanStep{ID: fmt.Sprint(i), Goal: fmt.Sprintf("step-%d", i), Status: "pending"})
	}
	tb.snapshot.Meta.Plan[0].Status = "completed"
	tb.snapshot.Meta.Plan[7] = view.PlanStep{ID: "7", Goal: "\x1b]0;bad\a运行\n中\x01" + strings.Repeat("宽", 40), Status: "in_progress"}
	screen(m)
	layout := m.lay
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PlanPlacement: "floating"})
	m.cur.todosExpanded = true
	// Out of order: the running step is 8th although only one step is done.
	mustContain(t, m, "⌄ TODOS 8/10", "○ 6. step-5", "○ 8. 运行 中", "○ 10. step-9", "…")
	mustNotContain(t, m, "step-0", "step-4", "\x01", "TODOS 8/10 运行", "TODOS 1/10", "TODOS 2/10")
	require.That(t, !strings.Contains(m.View().Content, "\x1b]0;bad"))
	g := m.lay.plan
	// The sanitized current step fits the narrow box on one row.
	head := strings.TrimSpace(ansi.Cut(strings.Split(screen(m), "\n")[g.y], m.lay.mainX+g.x, m.lay.mainX+g.x+g.w))
	require.That(t, head == "⌄ TODOS 8/10", head)
	require.That(t, g.h == 6 && tb.todoScroll == 5 && g.w == m.lay.mainW-2 && g.y == m.lay.bodyHeight, g)
	require.That(t, layout.bodyHeight == m.lay.bodyHeight+g.h && layout.editorTop == m.lay.editorTop && tb.offset == 0)
	x, y := m.lay.mainX+g.x+1, g.y+1
	m.click(tea.Mouse{Button: tea.MouseLeft, X: x, Y: y})
	m.transcriptTap(x, y, true)
	_, _, hit := m.transcriptCell(x, y, true)
	require.That(t, !hit && !m.sel.dragging && len(tb.folds) == 0 && !m.inspectorOpen())
	m.wheel(tea.Mouse{Button: tea.MouseWheelUp, X: x, Y: y})
	mustContain(t, m, "○ 3. step-2")
	mustNotContain(t, m, "运行 中")
	require.That(t, tb.offset == 0 && tb.todoScroll == 2, tb.offset, tb.todoScroll)
	m.wheel(tea.Mouse{Button: tea.MouseWheelDown, X: x, Y: y})
	mustContain(t, m, "○ 8. 运行 中")
	require.That(t, tb.offset == 0 && tb.todoScroll == 5, tb.offset, tb.todoScroll)
	m.wheel(tea.Mouse{Button: tea.MouseWheelDown, X: m.lay.mainX + 1, Y: m.lay.bodyTop})
	mustContain(t, m, "运行 中")
	require.That(t, tb.offset > 0 && m.lay.plan.x == g.x && m.lay.plan.y == g.y, tb.offset, tb.transcriptLines(), m.lay.plan)
	for _, size := range [][2]int{{52, 12}, {49, 28}, {90, 10}, {20, 4}, {80, 28}} {
		checkGeometry(t, m, size[0], size[1])
		g := m.lay.plan
		require.That(t, g.active == (size[1] >= 10) && g.h <= 6 && g.x+g.w <= m.lay.mainW && (!g.active || g.y+g.h == m.lay.editorTop-1), size, g)
	}
	mustContain(t, m, "⌄ TODOS 8/10", "○ 8. 运行 中")
	g = m.lay.plan
	x = m.lay.mainX + g.x + g.w - 1
	require.That(t, m.pointerShapeAt(x, g.y) == pointerHand)
	m.click(tea.Mouse{Button: tea.MouseLeft, X: x, Y: g.y})
	mustContain(t, m, "› TODOS 8/10 运行 中")
	mustNotContain(t, m, "○ 8. 运行 中")
	head = strings.TrimSpace(ansi.Cut(rowsOf(m)[m.lay.plan.y], g.x, g.x+g.w))
	require.That(t, strings.HasSuffix(head, "…") && ansi.StringWidth(head) <= g.w, head)
	require.That(t, m.lay.plan.h == 1 && !m.cur.todosExpanded)
}

// Queued messages stay above bottom todos, which sit directly on the
// status line; expanding grows the panel upwards and keeps that order.
func TestTodosBottomBelowQueuedMessages(t *testing.T) {
	m, tb := inspectorFixture(t, 88, 28, true, view.Item{ID: "long", Role: "assistant", Text: strings.Repeat("hello\n\n", 100)})
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PlanPlacement: "sidebar"})
	tb.follow = true
	tb.snapshot.Meta.FollowUp = []string{"排队消息正文"}
	tb.snapshot.Meta.Plan = []view.PlanStep{{Goal: "已完成一项", Status: "completed"}, {Goal: "进行中的事", Status: "in_progress"}, {Goal: "稍后", Status: "pending"}}
	check := func(h int) []string {
		t.Helper()
		tb.creating = true // a non-empty status line
		rows := strings.Split(ansi.Strip(m.View().Content), "\n")
		tb.creating = false
		g := m.lay.plan
		queued := slices.IndexFunc(rows, func(r string) bool { return strings.Contains(r, "排队消息正文") })
		status := m.lay.editorTop - 1
		require.That(t, g.active && g.x == 1 && g.h == h && g.y+g.h == status, g, status)
		// The running step is 2nd: 2/3, collapsed with its goal and no joiner.
		title := "⌄ TODOS 2/3"
		if h == 1 {
			title = "› TODOS 2/3 进行中的事"
		}
		require.That(t, queued >= 0 && queued < g.y && strings.TrimSpace(rows[g.y]) == title, queued, rows[g.y])
		require.That(t, strings.TrimSpace(rows[status]) != "" && strings.HasPrefix(rows[g.y], " "+title[:strings.Index(title, " ")]+" TODOS") && strings.HasPrefix(rows[status], " "), rows[status])
		// The arrow shares the list markers' column.
		for _, row := range rows[g.y+1 : g.y+g.h] {
			require.That(t, strings.HasPrefix(row, " ✓ ") || strings.HasPrefix(row, " ○ "), row)
		}
		return rows
	}
	rows := check(1)
	require.That(t, !strings.Contains(strings.Join(rows, "\n"), "○ 2. 进行中的事"))
	g := m.lay.plan
	m.click(tea.Mouse{X: m.lay.mainX + g.x + g.w - 1, Y: g.y, Button: tea.MouseLeft})
	rows = check(4)
	g = m.lay.plan
	require.That(t, m.cur.todosExpanded && strings.Contains(rows[g.y+2], "○ 2. 进行中的事") && strings.Contains(rows[g.y+3], "○ 3. 稍后"), rows[g.y:g.y+g.h])
	m.click(tea.Mouse{X: m.lay.mainX + g.x, Y: g.y, Button: tea.MouseLeft})
	check(1)
	require.That(t, !m.cur.todosExpanded)
	for _, size := range [][2]int{{48, 14}, {37, 18}, {12, 9}, {88, 28}} {
		checkGeometry(t, m, size[0], size[1])
		if g := m.lay.plan; g.active {
			require.That(t, g.y+g.h == m.lay.editorTop-1, size, g)
		}
	}
}
