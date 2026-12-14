package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func pct(v float64) *float64 { return &v }

func fixturePlans() proto.UsagePlans {
	return proto.UsagePlans{Plans: []view.PlanQuota{
		{Label: "Codex", Short: "Cx", RemainingPercent: pct(56), ResetAt: time.Now().Add(74 * time.Hour).UnixMilli()},
		{Label: "Claude", Short: "Cl", RemainingPercent: pct(25)},
	}}
}

func lastRow(m *Model) string {
	rows := strings.Split(screen(m), "\n")
	return rows[len(rows)-1]
}

// usageRow is the sidebar footer row and the first column of its plan-usage
// cells (the content start when there are none).
func usageRow(t *testing.T, m *Model) (x, y int) {
	t.Helper()
	screen(m) // lay out
	x, inner := m.sideContent()
	if u := render.SidebarFooterGeometry(inner, m.displayQuota(), m.daemonName()).Usage; !u.Empty() {
		x += u.Start
	}
	return x, m.height - 1
}

func TestPlanUsageFromProtocol(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodUsagePlans, func(proto.Frame) (any, *proto.Error) { return fixturePlans(), nil })
	drain(t, m, m.bootstrap())
	if got := lastRow(m); !strings.Contains(got, "56% | 25%") {
		t.Fatalf("usage row %q", got)
	}
	// Unknown shares are omitted; a measured 0% is still useful.
	drain(t, m, event(m, proto.EventUsageChanged, proto.UsagePlans{Plans: []view.PlanQuota{
		{Label: "Codex", Short: "Cx", RemainingPercent: pct(0)}, {Label: "Claude", Short: "Cl"},
	}}))
	if got := lastRow(m); !strings.Contains(got, " 0% ") || strings.Contains(got, " | ") {
		t.Fatalf("changed usage row %q", got)
	}
	drain(t, m, event(m, proto.EventUsageChanged, proto.UsagePlans{Plans: []view.PlanQuota{{Label: "Claude"}}}))
	require.That(t, !strings.Contains(lastRow(m), "%") && !m.usageRowAt(0, m.height-1), "unknown-only list kept a usage row or hover target")
	drain(t, m, event(m, proto.EventUsageChanged, proto.UsagePlans{}))
	// The dashboard's PLAN USAGE widget stays; only the sidebar row goes.
	require.That(t, !strings.Contains(lastRow(m), "%"), "empty plan list kept a usage row")
	// Reconnecting asks again.
	m.retry = time.Millisecond
	retry := m.update(wireMsg{gen: m.generation, closed: true})
	msg := retry().(retryMsg)
	drain(t, m, m.update(msg))
	expect(t, d, proto.MethodUsagePlans, nil)
	if got := lastRow(m); !strings.Contains(got, "56% | 25%") {
		t.Fatalf("usage row after reconnect %q", got)
	}
}

func TestPlanUsageOlderDaemonIsQuiet(t *testing.T) {
	m, d := modelFixture(t)
	m.usage = fixturePlans().Plans
	d.on(proto.MethodUsagePlans, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnknownMethod, Message: "unknown method"}
	})
	drain(t, m, m.bootstrap())
	if m.usage != nil || strings.Contains(lastRow(m), "%") || m.toast.text != "" {
		t.Fatalf("older daemon: usage %v, toast %q", m.usage, m.toast.text)
	}
	require.That(t, m.conn != nil, "unknown method disconnected")
}

func TestPlanUsageHoverDetail(t *testing.T) {
	for _, right := range []bool{false, true} {
		m, d := modelFixture(t)
		m.setLanguage(i18n.English) // the popup title is asserted in English
		m.opts.SidebarRight = right
		m.update(tea.WindowSizeMsg{Width: 120, Height: 36})
		focusLive(t, m, d, "a")
		planInSidebar(m)
		patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
			meta.Plan = []view.PlanStep{{ID: "1", Goal: "alpha", Status: "in_progress"}, {ID: "2", Goal: "beta", Status: "pending"}}
		})
		drain(t, m, event(m, proto.EventUsageChanged, fixturePlans()))
		x, y := usageRow(t, m)
		rows := strings.Split(screen(m), "\n")
		// Plan steps are divided from the usage row by a separator.
		sep := ansi.Cut(rows[y-1], x, x+10)
		if sep != strings.Repeat("─", 10) || !strings.Contains(rows[y-2], "beta") {
			t.Fatalf("right=%v: no separator above usage row: %q / %q", right, rows[y-2], rows[y-1])
		}
		// The row never restyles on hover; the detail waits for the delay.
		before := m.View().Content
		cmd := m.update(tea.MouseMotionMsg{X: x + 2, Y: y})
		if cmd == nil || !m.usageHover.on || m.usageHover.shown || strings.Contains(screen(m), "PLAN USAGE") {
			t.Fatalf("right=%v: detail opened without delay", right)
		}
		if got := m.pointerShapeAt(x+2, y); got != pointerHand {
			t.Fatalf("right=%v: pointer before hover delay = %q", right, got)
		}
		require.That(t, strings.Split(m.View().Content, "\n")[y] == strings.Split(before, "\n")[y], "hover restyled the usage row")
		// Moving along the row does not restart the timer.
		require.That(t, m.update(tea.MouseMotionMsg{X: x + 3, Y: y}) == nil, "timer restarted on the same row")
		// Leaving cancels: a stale timer cannot open the detail.
		stale := usageHoverMsg{m.usageHover.seq}
		m.update(tea.MouseMotionMsg{X: x + 2, Y: y - 3})
		m.update(stale)
		require.That(t, !m.usageHover.shown && !strings.Contains(screen(m), "PLAN USAGE"), "stale timer opened the detail")
		m.update(tea.MouseMotionMsg{X: x + 2, Y: y})
		m.update(stale)
		require.That(t, !m.usageHover.shown, "old timer opened the detail after re-entering")
		m.update(usageHoverMsg{m.usageHover.seq})
		box, bx, by, ok := m.usagePopup()
		require.Thatf(t, ok && by == y-len(box) && ansi.StringWidth(box[0]) == m.lay.sideW-1, "right=%v: popup %v at %d,%d", right, ok, bx, by)
		wantX := 0
		if right {
			wantX = m.width - m.lay.sideW + 1 // beside the divider
		}
		require.Thatf(t, bx == wantX, "right=%v: popup x %d, want %d", right, bx, wantX)
		rows = strings.Split(screen(m), "\n")
		if !strings.HasPrefix(ansi.Cut(rows[by], bx, bx+1), "╭") || !strings.Contains(rows[by+1], "PLAN USAGE") || !strings.Contains(rows[by+3], "Codex") {
			t.Fatalf("right=%v: popup not drawn:\n%s", right, strings.Join(rows[by:], "\n"))
		}
		if !strings.Contains(rows[by+3], "3d2h") && !strings.Contains(rows[by+3], "3d1h") {
			t.Fatalf("right=%v: countdown missing: %q", right, rows[by+3])
		}
		// The open detail follows a language switch.
		m.setLanguage(i18n.Chinese)
		if s := screen(m); !strings.Contains(s, "套餐用量") || strings.Contains(s, "PLAN USAGE") {
			t.Fatalf("right=%v: detail not in Chinese:\n%s", right, s)
		}
		m.setLanguage(i18n.English)
		// A popup owns the pointer: the detail closes and cannot reopen.
		drain(t, m, m.openHelp())
		if _, _, _, ok := m.usagePopup(); ok {
			t.Fatal("detail shown under a popup")
		}
		require.That(t, m.trackUsageHover(x+2, y) == nil && !m.usageHover.on && !strings.Contains(screen(m), "PLAN USAGE"), "usage row hoverable under a popup")
		if got := m.pointerShapeAt(x+2, y); got != pointerText {
			t.Fatalf("right=%v: pointer on inactive usage row = %q", right, got)
		}
		m.modals = nil
		// Moving off closes it.
		m.update(tea.MouseMotionMsg{X: x + 2, Y: y})
		m.update(usageHoverMsg{m.usageHover.seq})
		if _, _, _, ok := m.usagePopup(); !ok {
			t.Fatal("detail did not reopen")
		}
		m.update(tea.MouseMotionMsg{X: x + 2, Y: y - 5})
		require.That(t, !strings.Contains(screen(m), "PLAN USAGE"), "detail stayed after leaving")
	}
}

// The reset countdown uses the daemon's clock (DaemonInfo.Now offset).
func TestPlanUsageCountdownUsesDaemonClock(t *testing.T) {
	m, _ := modelFixture(t)
	m.skew = 2 * time.Hour
	m.usage = []view.PlanQuota{{Label: "Codex", Short: "Cx", RemainingPercent: pct(80), ResetAt: time.Now().Add(3 * time.Hour).UnixMilli()}}
	q := m.displayQuota()
	if got := q[0].ResetAt.Sub(q[0].Now); got < 59*time.Minute || got > 61*time.Minute {
		t.Fatalf("countdown base %v", got)
	}
}

func TestPlanUsageNeverOverflows(t *testing.T) {
	m, d := modelFixture(t)
	focusLive(t, m, d, "a")
	m.usage = []view.PlanQuota{
		{Label: "Codex", Short: "Cx", RemainingPercent: pct(4), ResetAt: time.Now().Add(time.Hour).UnixMilli()},
		{Label: "Claude", Short: "Cl", RemainingPercent: pct(24)},
		{Label: "A very long model window name that does not fit", RemainingPercent: pct(100)},
	}
	shown := 0
	for _, right := range []bool{false, true} {
		m.opts.SidebarRight = right
		for _, s := range [][2]int{{1, 1}, {4, 3}, {20, 7}, {40, 12}, {80, 24}, {140, 40}} {
			checkGeometry(t, m, s[0], s[1])
			if m.lay.sideW > 0 {
				x, y := usageRow(t, m)
				m.update(tea.MouseMotionMsg{X: x, Y: y})
				m.update(usageHoverMsg{m.usageHover.seq})
				if _, _, _, ok := m.usagePopup(); ok {
					shown++
				}
				checkGeometry(t, m, s[0], s[1])
				m.update(tea.MouseMotionMsg{X: 0, Y: 0})
			}
		}
		// The full-screen sidebar (narrow terminals) keeps the row.
		m.sideFocus = true
		checkGeometry(t, m, 80, 24)
		if !strings.Contains(lastRow(m), "4%") {
			t.Fatalf("full-screen sidebar lacks the usage row: %q", lastRow(m))
		}
		m.sideFocus = false
	}
	require.That(t, shown != 0, "the detail never opened")
}
