package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func TestLayoutNeverOverflows(t *testing.T) {
	m, d := modelFixture(t)
	sizes := [][2]int{{1, 1}, {4, 3}, {20, 7}, {40, 12}, {80, 24}, {140, 40}}
	for _, s := range sizes { // no session at all
		checkGeometry(t, m, s[0], s[1])
	}
	focusLive(t, m, d, "a")
	planInSidebar(m)
	m.recent = []proto.SessionSummary{{File: "/s/x.jsonl", Name: "一个很长很长很长很长很长的会话标题，带有中文和 emoji 🚀", Modified: time.Now().UnixMilli()}}
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.Statuses = map[string]string{"ext": "ACTIVE\x1b[31m red"}
		meta.Widgets = []proto.Widget{{Key: "w", Lines: []string{"Widget content", "two", "three", "four"}}}
		meta.Plan = []view.PlanStep{{ID: "1", Goal: "first step", Status: "completed"}, {ID: "2", Goal: "second step is long and keeps going", Status: "in_progress"}, {ID: "3", Goal: "third", Status: "pending"}}
		meta.Steering = []string{"queued message"}
		meta.Working = view.Working{Active: true, Present: true, Started: time.Now().Add(-75 * time.Second), Turn: 3, Input: 12000, Output: 3400}
	})
	mustContain(t, m, "ACTIVE", "Widget content", "second step", "queued message", "3 turns", "↑12k")
	mustNotContain(t, m, "\x1b[31m")
	for _, s := range sizes {
		checkGeometry(t, m, s[0], s[1])
	}
	typeText(t, m, "/")
	for _, s := range sizes {
		checkGeometry(t, m, s[0], s[1])
	}
	m.current().editor.SetValue("")
	m.current().comp = completion{}
	withDialogs(t, m, "a", proto.Dialog{ID: "s", Method: "select", Title: "A very long dialog title that will not fit anywhere at all", Message: "Line\nline\nline\nline", Options: []string{"one", "two", "three", "four", "five", "six", "seven", "eight", "nine"}, Created: time.Now().UnixMilli()})
	for _, s := range sizes {
		checkGeometry(t, m, s[0], s[1])
	}
	drain(t, m, m.openHelp())
	for _, s := range sizes {
		checkGeometry(t, m, s[0], s[1])
	}
	m.modals = nil
	m.sideFocus = true // full-screen sidebar on narrow terminals
	for _, s := range sizes {
		checkGeometry(t, m, s[0], s[1])
	}
	m.sideFocus = false
	m.update(wireMsg{gen: m.generation, closed: true})
	for _, s := range sizes {
		checkGeometry(t, m, s[0], s[1])
	}
}

func TestPlanLivesInSidebarTodo(t *testing.T) {
	m, d := modelFixture(t)
	m.update(tea.WindowSizeMsg{Width: 120, Height: 36})
	focusLive(t, m, d, "a")
	planInSidebar(m)
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.Plan = []view.PlanStep{{ID: "1", Goal: "alpha goal", Status: "in_progress"}, {ID: "2", Goal: "beta goal", Status: "pending"}}
	})
	rows := strings.Split(screen(m), "\n")
	side := m.sideX()
	found := -1
	for y, r := range rows {
		if strings.Contains(r, "alpha goal") {
			if c := ansi.StringWidth(r[:strings.Index(r, "alpha goal")]); c < side || c >= side+m.lay.sideW {
				t.Fatalf("plan drawn in the main pane: %q", r)
			}
			found = y
		}
	}
	require.That(t, found >= 0, "plan missing from sidebar")
	// Hovering the step shows its detail with the status.
	drain(t, m, m.update(tea.MouseMotionMsg{X: side + 3, Y: found}))
	mustContain(t, m, "in_progress")
	// Clicking the New session row opens a local draft: no request.
	ctx, _ := m.sidebarContext(m.height)
	layout := render.SidebarGeometry(m.height, ctx)
	drain(t, m, m.update(tea.MouseClickMsg{X: side + 3, Y: layout.NewRow, Button: tea.MouseLeft}))
	noRequest(t, d)
	require.That(t, m.sid() == "" && m.cur.explicit, "New session did not open a draft")
}

func TestCompletedPlanExpires(t *testing.T) {
	m, d := modelFixture(t)
	m.update(tea.WindowSizeMsg{Width: 120, Height: 36})
	focusLive(t, m, d, "a")
	planInSidebar(m)
	tb := m.byHandle("a")
	if cmd := func() tea.Cmd {
		tb.snapshot.Meta.Plan = []view.PlanStep{{ID: "1", Goal: "finished goal", Status: "completed"}}
		tb.dirty = true
		return tb.syncPlan()
	}(); cmd == nil {
		t.Fatal("completed plan has no expiry")
	}
	mustContain(t, m, "finished goal")
	m.update(planExpired{tab: tb.id, gen: tb.planGen})
	mustNotContain(t, m, "finished goal")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.Plan = append(meta.Plan, view.PlanStep{ID: "2", Goal: "new goal", Status: "pending"})
	})
	mustContain(t, m, "finished goal", "new goal")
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
	press(t, m, key(tea.KeyDown), key(tea.KeyDown, tea.ModCtrl))
	noRequest(t, d) // no answer was sent
	require.That(t, m.sid() == "b" && m.top() == nil && m.cur.ask == nil, "did not switch away from the dialog")
	press(t, m, key(tea.KeyUp, tea.ModCtrl))
	if p := m.cur.ask; m.sid() != "a" || p == nil || p.dialog != "q" || p.selected != 1 {
		t.Fatal("dialog not restored")
	}
}
