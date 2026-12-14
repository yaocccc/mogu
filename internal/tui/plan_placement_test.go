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

// planInSidebar makes the chat daemon advertise a plugin that places the
// plan in the sidebar; without one the plan is not shown at all.
func planInSidebar(m *Model) {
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
	// Where a sidebar placement would put the step: hovering it with a
	// placement shows the tooltip, without one nothing is there.
	planInSidebar(m)
	_, layout := sideLayout(m)
	require.That(t, layout.TodoCount == 1, layout)
	hover := tea.MouseMotionMsg{X: m.sideX() + 3, Y: layout.TodoStart}
	m.update(hover)
	_, shown := m.sidebarTooltipBox()
	ok, _ := m.needsTick(time.Now())
	require.That(t, shown && ok, "sidebar placement: no tooltip or animation")
	m.update(tea.MouseMotionMsg{X: m.lay.mainX + m.lay.mainW/2, Y: 0})
	check := func() {
		t.Helper()
		_, layout := sideLayout(m)
		mustNotContain(t, m, "alpha goal")
		ok, _ := m.needsTick(time.Now())
		require.That(t, layout.TodoCount == 0 && !m.lay.plan.active && !ok, layout)
		m.update(hover)
		_, shown := m.sidebarTooltipBox()
		require.That(t, !shown, "tooltip without a placement")
		m.update(tea.MouseMotionMsg{X: m.lay.mainX + m.lay.mainW/2, Y: 0})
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
		// where is "floating", "sidebar" or "" (not shown).
		check := func(where string) {
			t.Helper()
			_, layout := sideLayout(m)
			text := screen(m)
			require.That(t, strings.Count(text, "alpha goal") == min(1, len(where)), text)
			require.That(t, m.lay.plan.active == (where == "floating") && (layout.TodoCount == 1) == (where == "sidebar"), text)
			if where == "floating" {
				g := m.lay.plan
				require.That(t, g.x+g.w == m.lay.mainW-1 && g.y == m.lay.bodyTop, g)
				row := strings.Split(text, "\n")[g.y+1]
				x := m.lay.mainX + g.x
				require.That(t, strings.Contains(ansi.Cut(row, x, x+g.w), "alpha goal"), row)
			}
		}
		change := func(s string) {
			drain(t, m, event(m, proto.EventPluginPlanChanged, proto.PluginPlan{Placement: s}))
		}
		// The browsed daemon can disagree with the active chat in either direction.
		info := proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PlanPlacement: "floating"}
		m.workspace = &daemonScope{key: "other", info: info}
		m.setInfo(proto.DaemonInfo{PlanPlacement: "floating"})
		check("") // not advertised
		change("sidebar")
		require.That(t, m.info.PlanPlacement == "floating", "unsupported event accepted")
		m.setInfo(info)
		check("floating")
		for _, step := range [][2]string{{"sidebar", "sidebar"}, {"future", ""}, {"", ""}, {"sidebar", "sidebar"}} {
			change(step[0])
			check(step[1])
			change("floating")
			check("floating")
		}
		m.workspace.info.PlanPlacement = "sidebar"
		check("floating")
		m.workspace.info.PlanPlacement = ""
		change("sidebar")
		check("sidebar") // the browsed daemon cannot hide it either
		change("floating")
		m.workspace = nil
		frame := proto.Frame{Event: proto.EventPluginPlanChanged, Data: raw(proto.PluginPlan{Placement: "sidebar"})}
		m.update(wireMsg{gen: m.generation + 1, Message: client.Message{Frame: frame}})
		check("floating") // late frame from another connection
		m.setInfo(proto.DaemonInfo{Features: info.Features})
		check("") // reconnect without the plugin
		noRequest(t, d)
	})
}

func TestFloatingPlanFollowsSessionAndExpiry(t *testing.T) {
	m, d := wideFixture(t)
	m.sideHidden = true
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PlanPlacement: "floating"})
	a := focusLive(t, m, d, "a")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.Plan = []view.PlanStep{{ID: "one", Goal: "alpha goal", Status: "in_progress"}}
		meta.Status, meta.Busy = proto.StatusIdle, false
	})
	mustContain(t, m, "Todo 0/1", "alpha goal")
	ok, every := m.needsTick(time.Now())
	require.That(t, m.lay.sideW == 0 && ok && every == frameEvery, "animation stopped with sidebar hidden")
	b := focusLive(t, m, d, "b")
	mustNotContain(t, m, "Todo", "alpha goal")
	b.snapshot.Meta.Plan = []view.PlanStep{{ID: "two", Goal: "beta goal", Status: "completed"}}
	require.That(t, b.syncPlan() != nil)
	mustContain(t, m, "Todo 1/1", "beta goal")
	mustNotContain(t, m, "alpha goal")
	m.update(planExpired{tab: b.id, gen: b.planGen})
	mustNotContain(t, m, "beta goal", "Todo")
	drain(t, m, m.activate(a))
	mustContain(t, m, "alpha goal")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.Plan = nil })
	mustNotContain(t, m, "alpha goal", "Todo")
}

func TestFloatingPlanViewport(t *testing.T) {
	m, tb := inspectorFixture(t, 80, 28, false, writeTool(),
		view.Item{ID: "long", Role: "assistant", Text: strings.Repeat("message\n\n", 30)})
	for i := range 10 {
		tb.snapshot.Meta.Plan = append(tb.snapshot.Meta.Plan, view.PlanStep{ID: fmt.Sprint(i), Goal: fmt.Sprintf("step-%d", i), Status: "pending"})
	}
	tb.snapshot.Meta.Plan[0].Status = "completed"
	tb.snapshot.Meta.Plan[7] = view.PlanStep{ID: "7", Goal: "\x1b]0;bad\a运行\n中\x01" + strings.Repeat("宽", 40), Status: "in_progress"}
	baseline, layout := screen(m), m.lay
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PlanPlacement: "floating"})
	mustContain(t, m, "Todo 1/10", "8. 运行 中", "step-9", "…")
	mustNotContain(t, m, "step-0", "step-4", "\x01")
	require.That(t, !strings.Contains(m.View().Content, "\x1b]0;bad"))
	g := m.lay.plan
	require.That(t, g.h == 7 && g.w < m.lay.mainW/2 && g.h <= m.lay.bodyHeight/2, g)
	require.That(t, layout.bodyHeight == m.lay.bodyHeight && layout.editorTop == m.lay.editorTop && tb.offset == 0)
	before := strings.Split(baseline, "\n")
	for i, row := range strings.Split(screen(m), "\n") {
		if i >= g.h {
			require.That(t, row == before[i], "overlay changed rows below the box", i)
		}
	}
	x, y := m.lay.mainX+g.x+1, g.y+1
	_, foldable := m.transcriptFold(y)
	require.That(t, foldable, "expected a foldable tool under the box")
	m.click(tea.Mouse{Button: tea.MouseLeft, X: x, Y: y})
	m.transcriptTap(x, y, true)
	_, _, hit := m.transcriptCell(x, y, true)
	require.That(t, !hit && !m.sel.dragging && len(tb.folds) == 0 && !m.inspectorOpen())
	m.wheel(tea.Mouse{Button: tea.MouseWheelDown, X: x, Y: y})
	mustContain(t, m, "8. 运行 中")
	require.That(t, tb.offset > 0 && m.lay.plan.x == g.x && m.lay.plan.y == g.y, tb.offset, tb.transcriptLines(), m.lay.plan)
	checkGeometry(t, m, 52, 12) // one visible task; keep the running step
	mustContain(t, m, "8. 运行 中")
	require.That(t, m.lay.plan.h == 3, m.lay.plan)
	for _, size := range [][2]int{{49, 28}, {90, 10}, {20, 4}} {
		checkGeometry(t, m, size[0], size[1])
		require.That(t, !m.lay.plan.active, size)
	}
}
