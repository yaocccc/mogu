package tui

import (
	"fmt"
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

// fixtureFooter is what a planUsage-like plugin publishes: its own title,
// tones and countdowns.
func fixtureFooter() *view.PluginFooter {
	return &view.PluginFooter{Title: "Quota", TitleZh: "额度", Meters: []view.PluginMeter{
		{Label: "Codex", Short: "Cx", Percent: 56, ResetAt: time.Now().Add(74 * time.Hour).UnixMilli()},
		{Label: "Claude", Short: "Cl", Percent: 25, Tone: "warning"},
	}}
}

// setFooter installs a plugin footer on the foreground daemon.
func setFooter(m *Model, f *view.PluginFooter) {
	m.info.Features = []string{proto.FeaturePlugins}
	m.info.PluginFooter = f
}

func lastRow(m *Model) string {
	rows := strings.Split(screen(m), "\n")
	return rows[len(rows)-1]
}

// usageRow is the sidebar footer row and the first column of its plugin meter
// cells (the content start when there are none).
func usageRow(t *testing.T, m *Model) (x, y int) {
	t.Helper()
	screen(m) // lay out
	x, inner := m.sideContent()
	ctx, _ := m.sidebarContext(m.height)
	if u := render.SidebarFooterCellsFor(inner, ctx).Usage; !u.Empty() {
		x += u.Start
	}
	return x, m.height - 1
}

// Native plan usage alone never reaches the sidebar footer: only a plugin
// footer (daemon.info, then plugins.sidebarChanged replacements) does.
func TestPlanUsageFromProtocol(t *testing.T) {
	m, d := modelFixture(t)
	drain(t, m, m.bootstrap())
	syncDashboard(t, m)
	for len(d.requests) > 0 {
		require.That(t, (<-d.requests).Method != proto.MethodUsagePlans, "client requested native quotas")
	}
	if got := lastRow(m); strings.Contains(got, "%") || m.usageRowAt(0, m.height-1) {
		t.Fatalf("usage shown without a plugin: %q", got)
	}
	// Without pluginsV1 a footer is ignored.
	m.info.PluginFooter = fixtureFooter()
	require.That(t, !strings.Contains(lastRow(m), "%"), "footer shown without pluginsV1")
	setFooter(m, nil)
	drain(t, m, event(m, proto.EventPluginSidebarChanged, proto.PluginSidebar{Footer: fixtureFooter()}))
	if got := lastRow(m); !strings.Contains(got, "56% | 25%") {
		t.Fatalf("plugin footer row %q", got)
	}
	drain(t, m, event(m, proto.EventPluginSidebarChanged, proto.PluginSidebar{Footer: &view.PluginFooter{Title: "Quota", Meters: []view.PluginMeter{{Label: "Codex", Percent: 0}}}}))
	if got := lastRow(m); !strings.Contains(got, " 0%") || strings.Contains(got, " | ") {
		t.Fatalf("changed footer row %q", got)
	}
	// A replacement without a footer (plugin unloaded) clears it.
	drain(t, m, event(m, proto.EventPluginSidebarChanged, proto.PluginSidebar{}))
	require.That(t, !strings.Contains(lastRow(m), "%") && !m.usageRowAt(0, m.height-1), "unloaded footer kept a row or hover target")
}

func TestPlanUsageHoverDetail(t *testing.T) {
	for _, right := range []bool{false, true} {
		m, d := modelFixture(t)
		m.setLanguage(i18n.English) // the popup title is asserted in English
		m.opts.SidebarRight = right
		m.update(tea.WindowSizeMsg{Width: 120, Height: 36})
		focusLive(t, m, d, "a")
		enableTodos(m)
		patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
			meta.Plan = []view.PlanStep{{ID: "1", Goal: "alpha", Status: "in_progress"}, {ID: "2", Goal: "beta", Status: "pending"}}
		})
		setFooter(m, fixtureFooter())
		x, y := usageRow(t, m)
		rows := strings.Split(screen(m), "\n")
		// A plan in the main pane must not insert a divider above the footer.
		require.That(t, !strings.Contains(ansi.Cut(rows[y-1], x, x+10), "─"), rows[y-1])
		mustContain(t, m, "beta")
		// The row never restyles on hover; the detail waits for the delay.
		before := m.View().Content
		cmd := m.update(tea.MouseMotionMsg{X: x + 2, Y: y})
		if cmd == nil || !m.usageHover.on || m.usageHover.shown || strings.Contains(screen(m), "Quota") {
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
		require.That(t, !m.usageHover.shown && !strings.Contains(screen(m), "Quota"), "stale timer opened the detail")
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
		if !strings.HasPrefix(ansi.Cut(rows[by], bx, bx+1), "╭") || !strings.Contains(rows[by+1], "Quota") || !strings.Contains(rows[by+3], "Codex") {
			t.Fatalf("right=%v: popup not drawn:\n%s", right, strings.Join(rows[by:], "\n"))
		}
		if !strings.Contains(rows[by+3], "3d2h") && !strings.Contains(rows[by+3], "3d1h") {
			t.Fatalf("right=%v: countdown missing: %q", right, rows[by+3])
		}
		// The plugin's tone colors the detail; no threshold applies.
		if !strings.Contains(rows[by+4], "25%") || !strings.Contains(m.View().Content, paint("25%", m.opts.Theme.Warning)) {
			t.Fatalf("right=%v: tone missing: %q", right, rows[by+4])
		}
		// The open detail follows a language switch (the plugin's titleZh).
		m.setLanguage(i18n.Chinese)
		if s := screen(m); !strings.Contains(s, "额度") || strings.Contains(s, "Quota") {
			t.Fatalf("right=%v: detail not in Chinese:\n%s", right, s)
		}
		m.setLanguage(i18n.English)
		// A popup owns the pointer: the detail closes and cannot reopen.
		drain(t, m, m.openHelp())
		if _, _, _, ok := m.usagePopup(); ok {
			t.Fatal("detail shown under a popup")
		}
		require.That(t, m.trackUsageHover(x+2, y) == nil && !m.usageHover.on && !strings.Contains(screen(m), "Quota"), "usage row hoverable under a popup")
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
		require.That(t, !strings.Contains(screen(m), "Quota"), "detail stayed after leaving")
		// Unloading the plugin closes an open detail.
		m.update(tea.MouseMotionMsg{X: x + 2, Y: y})
		m.update(usageHoverMsg{m.usageHover.seq})
		drain(t, m, event(m, proto.EventPluginSidebarChanged, proto.PluginSidebar{}))
		if _, _, _, ok := m.usagePopup(); ok || strings.Contains(screen(m), "Quota") {
			t.Fatalf("right=%v: detail stayed after unload", right)
		}
	}
}

// Details are hover-only rows: never in the compact row. A footer with only
// details shows a neutral entry that opens them; removing them drops it.
func TestPlanUsageHoverOnlyDetails(t *testing.T) {
	m, d := modelFixture(t)
	m.setLanguage(i18n.English)
	m.update(tea.WindowSizeMsg{Width: 120, Height: 36})
	focusLive(t, m, d, "a")
	reset := time.Now().Add(90 * time.Minute).UnixMilli()
	details := []view.PluginFooterDetail{
		{Label: "codex · Codex 5h", Value: "42%", Tone: "danger", ResetAt: reset},
		{Label: "codex · Codex credits", Value: "9.25"},
		{Label: "bad\x1b[31m", Value: "\n"}, // no text left: dropped
	}
	open := func() []string {
		t.Helper()
		x, y := usageRow(t, m)
		m.update(tea.MouseMotionMsg{X: x, Y: y})
		m.update(usageHoverMsg{m.usageHover.seq})
		box, _, by, ok := m.usagePopup()
		require.That(t, ok, "detail did not open")
		return strings.Split(screen(m), "\n")[by : by+len(box)]
	}
	// Details only: a neutral entry, no percentages in the row.
	setFooter(m, &view.PluginFooter{Title: "Quota", Meters: []view.PluginMeter{}, Details: details})
	row := lastRow(m)
	require.That(t, strings.Contains(row, "…") && !strings.Contains(row, "%"), row)
	box := strings.Join(open(), "\n")
	require.That(t, strings.Contains(box, "Codex 5h") && strings.Contains(box, "42%"), box)
	require.That(t, strings.Contains(box, "Codex credits") && strings.Contains(box, "9.25") && !strings.Contains(box, "bad"), box)
	content := m.View().Content
	toned := strings.Contains(content, paint("42% 1h30m", m.opts.Theme.Error)) || strings.Contains(content, paint("42% 1h29m", m.opts.Theme.Error))
	require.That(t, toned, "detail tone or countdown missing", box)
	// With meters the compact row is unchanged; details follow the meters.
	f := fixtureFooter()
	f.Details = details[:1]
	setFooter(m, f)
	row = lastRow(m)
	require.That(t, strings.Contains(row, "56% | 25%") && !strings.Contains(row, "42%") && !strings.Contains(row, "…"), row)
	rows := open()
	require.That(t, strings.Contains(rows[3], "Codex") && strings.Contains(rows[4], "Claude") && strings.Contains(rows[5], "Codex 5h"), strings.Join(rows, "\n"))
	// Removing the details (or all valid ones) removes the entry and the target.
	m.update(tea.MouseMotionMsg{X: 0, Y: 0})
	drain(t, m, event(m, proto.EventPluginSidebarChanged, proto.PluginSidebar{Footer: &view.PluginFooter{Title: "Quota", Meters: []view.PluginMeter{}, Details: details[2:]}}))
	row = lastRow(m)
	require.That(t, !strings.Contains(row, "…") && !m.usageRowAt(m.width-2, m.height-1), row)
	_, meters := m.footerMeters()
	require.That(t, len(meters) == 0 && len(m.footerDetails()) == 0, meters)
}

func TestMeterFooterPopoverModes(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, _ := wideFixture(t)
		m.opts.SidebarRight = right
		m.setLanguage(i18n.English)
		f := fixtureFooter()
		f.Variant, f.Popover = "minimal", "click"
		f.Details = []view.PluginFooterDetail{{Label: "Worker", Value: "active"}}
		setFooter(m, f)
		x, y := usageRow(t, m)
		require.That(t, strings.Contains(lastRow(m), "56% +1") && !strings.Contains(lastRow(m), "25%"))
		m.update(tea.MouseMotionMsg{X: x, Y: y})
		m.update(usageHoverMsg{m.usageHover.seq})
		mustNotContain(t, m, "Worker")
		clickAt(t, m, x, y)
		m.update(tea.MouseMotionMsg{X: x, Y: 1})
		mustContain(t, m, "Quota", "Codex", "Claude", "Worker", "active")
		clickAt(t, m, x, y)
		mustNotContain(t, m, "Worker")
		clickAt(t, m, x, y)
		press(t, m, key(tea.KeyEscape))
		mustNotContain(t, m, "Worker")
		clickAt(t, m, x, y)
		// An outside click dismisses the frame but still reaches the selector.
		_, daemon, _, _ := footerCells(t, m)
		clickAt(t, m, daemon, y)
		require.That(t, m.top() != nil && m.top().tag == "daemon" && !m.usageHover.on)
		press(t, m, key(tea.KeyEscape))

		f.Variant, f.Popover = "compact", "none"
		require.That(t, strings.Contains(lastRow(m), "56% | 25%") && m.footerTarget(x, y) == "")
		m.update(tea.MouseMotionMsg{X: x, Y: y})
		clickAt(t, m, x, y)
		mustNotContain(t, m, "Worker")
		f.Popover = "hover"
		m.update(tea.MouseMotionMsg{X: x, Y: y})
		m.update(usageHoverMsg{m.usageHover.seq})
		mustContain(t, m, "Worker")
		clickAt(t, m, x, y)
		setFooter(m, fixtureFooter())
		mustNotContain(t, m, "Worker", "Quota")
		require.That(t, !m.usageHover.on, "replacement inherited the pin")
	})
}

// A detail taller than the room above the footer scrolls instead of vanishing.
func TestPlanUsageTallDetailScrolls(t *testing.T) {
	m, d := modelFixture(t)
	m.setLanguage(i18n.English)
	m.update(tea.WindowSizeMsg{Width: 120, Height: 24})
	focusLive(t, m, d, "a")
	var details []view.PluginFooterDetail
	for i := range 40 {
		details = append(details, view.PluginFooterDetail{Label: fmt.Sprintf("Row%02d", i), Value: "1"})
	}
	setFooter(m, &view.PluginFooter{Title: "Quota", Meters: []view.PluginMeter{}, Details: details})
	x, y := usageRow(t, m)
	m.update(tea.MouseMotionMsg{X: x, Y: y})
	m.update(usageHoverMsg{m.usageHover.seq})
	box := func() string {
		t.Helper()
		rows, _, by, ok := m.usagePopup()
		require.That(t, ok && by >= 0, "tall detail did not open")
		return strings.Join(strings.Split(screen(m), "\n")[by:by+len(rows)], "\n")
	}
	first := box()
	require.That(t, strings.Contains(first, "Quota") && strings.Contains(first, "Row00") && strings.Contains(first, "↕ 1-") && !strings.Contains(first, "Row39"), first)
	wheel := func(b tea.MouseButton, n int) {
		for range n {
			m.update(tea.MouseWheelMsg{X: x, Y: y, Button: b})
		}
	}
	wheel(tea.MouseWheelDown, 100) // clamped at the end
	last := box()
	require.That(t, strings.Contains(last, "Quota") && strings.Contains(last, "Row39") && strings.Contains(last, "/40") && !strings.Contains(last, "Row00"), last)
	wheel(tea.MouseWheelUp, 1)
	require.That(t, strings.Contains(box(), "Row38") && !strings.Contains(box(), "Row39"), box())
	wheel(tea.MouseWheelUp, 100)
	require.That(t, box() == first, box())
	// Leaving closes the detail and resets its position.
	wheel(tea.MouseWheelDown, 5)
	m.update(tea.MouseMotionMsg{X: x, Y: y - 3})
	_, _, _, ok := m.usagePopup()
	require.That(t, !ok && m.usageHover.top == 0 && !m.scrollUsagePopup(1), "detail stayed open after leaving")
	m.update(tea.MouseMotionMsg{X: x, Y: y})
	m.update(usageHoverMsg{m.usageHover.seq})
	require.That(t, box() == first, box())
}

// The reset countdown uses the daemon's clock (DaemonInfo.Now offset).
func TestPlanUsageCountdownUsesDaemonClock(t *testing.T) {
	m, _ := modelFixture(t)
	m.skew = 2 * time.Hour
	setFooter(m, &view.PluginFooter{Title: "Q", Meters: []view.PluginMeter{{Label: "Codex", Percent: 80, ResetAt: time.Now().Add(3 * time.Hour).UnixMilli()}}})
	_, f := m.footerMeters()
	if got := f[0].ResetAt.Sub(f[0].Now); got < 59*time.Minute || got > 61*time.Minute {
		t.Fatalf("footer countdown base %v", got)
	}
}

func TestPlanUsageNeverOverflows(t *testing.T) {
	m, d := modelFixture(t)
	focusLive(t, m, d, "a")
	setFooter(m, &view.PluginFooter{Title: "Plan usage", Meters: []view.PluginMeter{
		{Label: "Codex", Short: "Cx", Percent: 4, Tone: "danger", ResetAt: time.Now().Add(time.Hour).UnixMilli()},
		{Label: "Claude", Short: "Cl", Percent: 24, Tone: "warning"},
		{Label: "A very long model window name that does not fit", Percent: 100},
	}})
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
