package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// footerCells returns the screen row of the sidebar footer and the screen
// columns of its daemon button, a gap cell and the last content cell, where
// the removed settings button used to be.
func footerCells(t *testing.T, m *Model) (y, daemon, gap, end int) {
	t.Helper()
	screen(m)
	start, inner := m.sideContent()
	if inner < 5 {
		t.Fatalf("sidebar too narrow: %d", inner)
	}
	return m.height - 1, start, start + inner/2, start + inner - 1
}

func TestSidebarFooterButtonsWithoutUsage(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, d := wideFixture(t)
		m.setLanguage(i18n.English)
		m.opts.SidebarRight = right
		focusLive(t, m, d, "a")
		m.usage = nil
		y, daemon, gap, end := footerCells(t, m)
		if row := lastRow(m); !strings.Contains(row, "●") || strings.ContainsAny(row, "☰⚙") {
			t.Fatalf("footer %q", row)
		}
		if m.footerTarget(daemon, y) != footerDaemon || m.footerTarget(end, y) != "" || m.footerTarget(gap, y) != "" {
			t.Fatal("footer targets")
		}
		// No plans: hovering never arms the usage detail.
		if m.trackUsageHover(gap, y) != nil || m.usageHover.on {
			t.Fatal("usage hover without plans")
		}
		// A gap is not a button.
		clickAt(t, m, gap, y)
		if m.top() != nil {
			t.Fatal("gap opened a popup")
		}
		// The former settings cell opens nothing.
		clickAt(t, m, end, y)
		if m.top() != nil {
			t.Fatalf("footer end opened %+v", m.top())
		}
		// The daemon selector lists the current daemon as a two-line card
		// (name, then address and status) and a separate add button.
		clickAt(t, m, daemon, y)
		p := m.top()
		if p == nil || p.tag != "daemon" || daemonState(t, m).entries() != 1 {
			t.Fatalf("daemon menu %+v", p)
		}
		s := screen(m)
		for _, want := range []string{"DAEMON", "Current daemon", "127.0.0.1:", "online", "+ Add daemon"} {
			if !strings.Contains(s, want) {
				t.Fatalf("daemon menu lacks %q:\n%s", want, s)
			}
		}
		// Only name, address and status: no counts, versions or uptime.
		for _, gone := range []string{"PID", "mogud", "Protocol", "running", "Name daemon", "current"} {
			if strings.Contains(s, gone) {
				t.Fatalf("daemon menu still shows %q:\n%s", gone, s)
			}
		}
		press(t, m, key(tea.KeyEnter))
		if m.top() != nil {
			t.Fatal("Enter did not close the menu")
		}
		noRequest(t, d)
	})
}

func TestSidebarDaemonMenuSanitizesHost(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	m.info.Hostname = "build\x1b[2J-box\n"
	y, daemon, _, _ := footerCells(t, m)
	clickAt(t, m, daemon, y)
	out := m.View().Content
	if strings.Contains(out, "\x1b[2J") || !strings.Contains(screen(m), "build[2J-box") && !strings.Contains(screen(m), "build-box") {
		t.Fatalf("hostname not sanitized:\n%s", screen(m))
	}
	press(t, m, key(tea.KeyEscape))
	if m.top() != nil {
		t.Fatal("Esc did not close the menu")
	}
}

func TestSidebarFooterConnectionState(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	if ctx, _ := m.sidebarContext(m.height); !ctx.Connected {
		t.Fatal("connected daemon shown as disconnected")
	}
	m.retry = 1
	retry := m.update(wireMsg{gen: m.generation, closed: true})
	if ctx, _ := m.sidebarContext(m.height); ctx.Connected {
		t.Fatal("lost connection shown as connected")
	}
	m.setLanguage(i18n.English)
	y, daemon, _, _ := footerCells(t, m)
	clickAt(t, m, daemon, y)
	if s := screen(m); !strings.Contains(s, "offline") || strings.Contains(s, "online") {
		t.Fatalf("menu does not show the lost connection:\n%s", screen(m))
	}
	press(t, m, key(tea.KeyEscape))
	drain(t, m, m.update(retry().(retryMsg)))
	if ctx, _ := m.sidebarContext(m.height); !ctx.Connected {
		t.Fatal("reconnected daemon shown as disconnected")
	}
}

// With plans, only the usage cells arm the usage detail.
func TestSidebarFooterUsageHoverOnlyOnUsage(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, d := wideFixture(t)
		m.opts.SidebarRight = right
		focusLive(t, m, d, "a")
		m.usage = fixturePlans().Plans
		y, daemon, _, _ := footerCells(t, m)
		for _, x := range []int{daemon} {
			if m.trackUsageHover(x, y) != nil || m.usageHover.on {
				t.Fatalf("button at %d armed the usage detail", x)
			}
		}
		ux, _ := usageRow(t, m)
		if m.footerTarget(ux, y) != footerUsage || m.trackUsageHover(ux, y) == nil || !m.usageHover.on {
			t.Fatal("usage cells did not arm the detail")
		}
	})
}

// The full-screen sidebar of narrow terminals: the footer end opens nothing.
func TestSidebarFooterFullScreen(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	m.update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.sideFocus = true
	y, _, _, end := footerCells(t, m)
	if !m.lay.fullSide {
		t.Fatal("not full screen")
	}
	clickAt(t, m, end, y)
	if p := m.top(); p != nil {
		t.Fatalf("footer end opened %+v", p)
	}
}

// The footer stays usable without dismissing a pending request.
func TestSidebarFooterKeepsDialog(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	withDialogs(t, m, "a", proto.Dialog{ID: "q", Method: "confirm", Title: "Continue?"})
	q := m.cur.ask
	y, daemon, _, end := footerCells(t, m)
	clickAt(t, m, end, y)
	clickAt(t, m, daemon, y)
	if p := m.top(); p == nil || p.tag != "daemon" || q == nil || m.cur.ask != q {
		t.Fatal("footer menu should open without discarding the answer draft")
	}
}

// daemonState is the open daemon menu's state.
func daemonState(t *testing.T, m *Model) *daemonMenu {
	t.Helper()
	p := m.top()
	if p == nil || p.tag != "daemon" {
		t.Fatalf("no daemon menu: %+v", p)
	}
	return p.stash.(*daemonMenu)
}

// daemonBox draws a frame and returns the menu's geometry, state and its
// rows as plain text, box-relative.
func daemonBox(t *testing.T, m *Model) (popupGeom, *daemonMenu, []string) {
	t.Helper()
	lines := strings.Split(ansi.Strip(screen(m)), "\n")
	g, st := m.lay.popup, daemonState(t, m)
	x := daemonScreenX(m, g, 0)
	var rows []string
	for r := 0; r < g.h; r++ {
		rows = append(rows, ansi.Cut(lines[g.y+r], x, x+g.w))
	}
	return g, st, rows
}

// daemonScreenX is the screen column of box column col.
func daemonScreenX(m *Model, g popupGeom, col int) int {
	x := g.x + col
	if !g.screen {
		x += m.lay.mainX
	}
	return x
}

func clickBox(t *testing.T, m *Model, g popupGeom, col, row int) {
	t.Helper()
	clickAt(t, m, daemonScreenX(m, g, col), g.y+row)
}

func hoverBox(m *Model, g popupGeom, col, row int) {
	m.update(tea.MouseMotionMsg{X: daemonScreenX(m, g, col), Y: g.y + row})
}

// cardRow is the box row of entry i's first line; addRow the add button's.
func cardRow(st *daemonMenu, i int) int { return daemonCardTop + 2*(i-st.top) }
func addRow(st *daemonMenu) int         { return daemonCardTop + 2*st.count + 1 }

// moreCol is the box column of a card's ⋯.
func moreCol(st *daemonMenu) int { return 2 + st.inner - 2 }

// The daemon menu opens above the footer on the selector's side, like the
// web client's bottom-left switcher, and owns the clicks it covers.
func TestSidebarDaemonMenuAnchored(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		for _, width := range []int{120, 200} {
			m, d := wideFixture(t)
			m.setLanguage(i18n.English)
			m.opts.SidebarRight = right
			m.update(tea.WindowSizeMsg{Width: width, Height: 36})
			focusLive(t, m, d, "a")
			y, daemon, _, end := footerCells(t, m)
			cur := m.cur
			clickAt(t, m, daemon, y)
			g, st, rows := daemonBox(t, m)
			if !g.screen || g.y+g.h != y || g.x < 0 || g.x+g.w > m.width {
				t.Fatalf("width %d: menu %+v not above footer row %d", width, g, y)
			}
			if !right && g.x > daemon || right && g.x+g.w < end+1 {
				t.Fatalf("width %d: menu %+v not on the selector side", width, g)
			}
			if !strings.Contains(rows[1], "DAEMON") || !strings.Contains(rows[cardRow(st, 0)], "Current daemon") || !strings.Contains(rows[cardRow(st, 0)+1], "online") || !strings.Contains(rows[addRow(st)], "+ Add daemon") {
				t.Fatalf("width %d: menu rows %q", width, rows)
			}
			// A click on the covered sidebar rows stays in the menu.
			clickBox(t, m, g, 1, 1)
			if m.top() == nil || m.cur != cur {
				t.Fatal("click passed through the menu")
			}
			// The trigger again closes it, and does not reopen it.
			clickAt(t, m, daemon, y)
			if m.top() != nil {
				t.Fatal("trigger did not close the menu")
			}
			// Outside blank space closes it too.
			clickAt(t, m, daemon, y)
			clickAt(t, m, m.lay.mainX+m.lay.mainW/2, 1)
			if m.top() != nil {
				t.Fatal("outside click did not close the menu")
			}
			// The current daemon's card closes it.
			clickAt(t, m, daemon, y)
			g, st, _ = daemonBox(t, m)
			clickBox(t, m, g, 3, cardRow(st, 0)+1)
			if m.top() != nil {
				t.Fatal("choosing the current daemon did not close the menu")
			}
			// The footer end is an outside click.
			clickAt(t, m, daemon, y)
			screen(m)
			clickAt(t, m, end, y)
			if m.top() != nil {
				t.Fatalf("footer end left %+v open", m.top())
			}
			noRequest(t, d)
		}
	})
}

// Without a visible sidebar the menu falls back to an ordinary popup.
func TestSidebarDaemonMenuNarrowFallback(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	m.update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.sideFocus = true
	y, daemon, _, _ := footerCells(t, m)
	clickAt(t, m, daemon, y)
	g, st, rows := daemonBox(t, m)
	if m.lay.popup.screen || !g.active || m.sideFocus || !strings.Contains(rows[addRow(st)], "+") {
		t.Fatalf("fallback popup %+v %q", g, rows)
	}
	press(t, m, key(tea.KeyEscape))
	if m.top() != nil {
		t.Fatal("Esc did not close")
	}
}

// The add button opens the pairing form; a saved card without a remembered
// credential reopens it for that address. Nothing is dialed or sent to the
// connected daemon.
func TestSidebarDaemonMenuAddOpensPairing(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, d := wideFixture(t)
		m.setLanguage(i18n.English)
		m.opts.SidebarRight = right
		focusLive(t, m, d, "a")
		y, daemon, _, _ := footerCells(t, m)
		clickAt(t, m, daemon, y)
		g, st, _ := daemonBox(t, m)
		clickBox(t, m, g, 3, addRow(st))
		f := pairForm(t, m)
		if f.focus != pairFieldAddress || !strings.Contains(screen(m), "Address or invite link") {
			t.Fatalf("form %+v\n%s", f, screen(m))
		}
		press(t, m, key(tea.KeyEscape))
		if st := daemonState(t, m); st.selected != st.entries() {
			t.Fatalf("Esc did not return to the add button: %+v", st)
		}
		press(t, m, key(tea.KeyEscape))
		if err := config.AddDaemonBookmark("wss://box:7777/mogu"); err != nil {
			t.Fatal(err)
		}
		clickAt(t, m, daemon, y)
		g, st, _ = daemonBox(t, m)
		clickBox(t, m, g, 3, cardRow(st, 1)+1)
		f = pairForm(t, m)
		if f.values[pairFieldAddress] != "wss://box:7777/mogu" || f.focus != pairFieldPIN || !strings.Contains(f.message, "pair again") {
			t.Fatalf("saved card %+v", f)
		}
		noRequest(t, d)
	})
}

// Many saved daemons scroll; the add button stays below the list, outside
// the scrolled window, and never covers or moves with the cards.
func TestSidebarDaemonMenuAddStaysFixed(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	focusLive(t, m, d, "a")
	for _, u := range []string{"ws://a1:1", "ws://a2:1", "ws://a3:1", "ws://a4:1", "ws://a5:1", "ws://a6:1", "ws://a7:1", "ws://a8:1"} {
		if err := config.AddDaemonBookmark(u); err != nil {
			t.Fatal(err)
		}
	}
	m.openDaemonMenu()
	g, st, rows := daemonBox(t, m)
	if st.entries() != 9 || st.count >= 9 || !strings.Contains(rows[1], "9") || !strings.Contains(rows[addRow(st)], "+ Add daemon") {
		t.Fatalf("long list %+v %q", st, rows)
	}
	for i := 0; i < 8; i++ {
		press(t, m, key(tea.KeyDown))
	}
	g2, st, rows := daemonBox(t, m)
	if st.selected != 8 || st.top == 0 || g2.h != g.h || !strings.Contains(rows[cardRow(st, 8)], "a8:1") || !strings.Contains(rows[addRow(st)], "+ Add daemon") {
		t.Fatalf("scrolled %+v %q", st, rows)
	}
	// The wheel moves through the cards too.
	m.update(tea.MouseWheelMsg{X: daemonScreenX(m, g2, 3), Y: g2.y + 3, Button: tea.MouseWheelUp})
	if st.selected != 7 {
		t.Fatalf("wheel selection %d", st.selected)
	}
	clickBox(t, m, g2, 3, addRow(st))
	pairForm(t, m)
	noRequest(t, d)
}

// An invalid address is refused locally with a fixed message and nothing is
// saved; Esc returns to the menu.
func TestSidebarDaemonMenuRejectsAndCancels(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	focusLive(t, m, d, "a")
	called := false
	m.pairDaemon = func(context.Context, string, string, string, func(string)) (string, error) {
		called = true
		return "", nil
	}
	m.openDaemonMenu()
	press(t, m, key(tea.KeyUp))    // wraps to the add button
	press(t, m, key(tea.KeyEnter)) // keyboard on the add button
	pairForm(t, m)
	typeText(t, m, "ws://h:1/?token=SECRET")
	press(t, m, key(tea.KeyEnter))
	f := pairForm(t, m)
	if !f.failed || f.busy() || strings.Contains(screen(m), "SECRET") || called {
		t.Fatalf("invalid link accepted: %+v", f)
	}
	press(t, m, key(tea.KeyEscape))
	if st := daemonState(t, m); st.selected != st.entries() {
		t.Fatalf("cancel did not return to the add button: %+v", st)
	}
	press(t, m, key(tea.KeyEscape))
	if m.top() != nil {
		t.Fatal("Esc did not close the menu")
	}
	if saved, err := config.DaemonBookmarks(); err != nil || len(saved) != 0 {
		t.Fatalf("saved %v %v", saved, err)
	}
	noRequest(t, d)
}

// The narrow fallback popup opens the pairing form too.
func TestSidebarDaemonMenuAddNarrow(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	m.update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.sideFocus = true
	y, daemon, _, _ := footerCells(t, m)
	clickAt(t, m, daemon, y)
	screen(m)
	if m.lay.popup.screen {
		t.Fatal("not the fallback popup")
	}
	press(t, m, key(tea.KeyUp)) // wraps to the add button
	press(t, m, key(tea.KeyEnter))
	pairForm(t, m)
	noRequest(t, d)
}

// A daemon is named from its card's ⋯ with the keyboard; the current daemon
// offers no Delete. The footer then shows "● name ›", whose cells are
// exactly the selector's hit target; an empty name restores the default.
func TestSidebarDaemonNameKeyboard(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, d := wideFixture(t)
		m.setLanguage(i18n.English)
		m.opts.SidebarRight = right
		focusLive(t, m, d, "a")
		m.openDaemonMenu()
		_, st, rows := daemonBox(t, m)
		if !strings.Contains(rows[cardRow(st, 0)], "⋯") {
			t.Fatalf("focused card has no ⋯: %q", rows)
		}
		press(t, m, key(tea.KeyRight))
		_, st, rows = daemonBox(t, m)
		if st.more != 0 || !strings.Contains(strings.Join(rows, "\n"), "Name") || strings.Contains(strings.Join(rows, "\n"), "Delete") {
			t.Fatalf("current daemon actions %+v %q", st, rows)
		}
		press(t, m, key(tea.KeyLeft))
		if st.more != -1 || m.top() == nil {
			t.Fatal("left did not close the actions")
		}
		press(t, m, key(tea.KeyRight), key(tea.KeyEnter))
		if p := m.top(); p == nil || p.kind != kindInput {
			t.Fatalf("name prompt %+v", p)
		}
		typeText(t, m, "构建机")
		press(t, m, key(tea.KeyEnter))
		aliases, err := config.DaemonAliases()
		if err != nil || aliases[m.daemonKey()] != "构建机" || !strings.HasSuffix(m.daemonKey(), "/ws") {
			t.Fatalf("aliases %v %v key %q", aliases, err, m.daemonKey())
		}
		if _, _, rows := daemonBox(t, m); !strings.Contains(strings.Join(rows, "\n"), "构建机") {
			t.Fatalf("menu not reopened with the name: %q", rows)
		}
		press(t, m, key(tea.KeyEscape))
		y, _, _, _ := footerCells(t, m)
		start, inner := m.sideContent()
		ctx, _ := m.sidebarContext(m.height)
		cells := render.SidebarFooterGeometry(inner, ctx.Usage, ctx.DaemonName)
		row := ansi.Strip(lastRow(m))
		if got := ansi.Cut(lastRow(m), start+cells.Daemon.Start, start+cells.Daemon.End); ansi.Strip(got) != "● 构建机 ›" {
			t.Fatalf("footer %q selector %q", row, ansi.Strip(got))
		}
		for x := start + cells.Daemon.Start; x < start+cells.Daemon.End; x++ {
			if m.footerTarget(x, y) != footerDaemon {
				t.Fatalf("cell %d of the name is not the selector", x)
			}
		}
		// Clearing restores the default footer.
		clickAt(t, m, start+cells.Daemon.End-1, y)
		press(t, m, key(tea.KeyRight), key(tea.KeyEnter))
		if p := m.top(); p == nil || p.edit.Value() != "构建机" {
			t.Fatalf("prompt not prefilled: %+v", p)
		}
		for range []rune("构建机") {
			press(t, m, key(tea.KeyBackspace))
		}
		press(t, m, key(tea.KeyEnter))
		press(t, m, key(tea.KeyEscape))
		if !strings.Contains(ansi.Strip(lastRow(m)), "● ›") || m.daemonName() != "" {
			t.Fatalf("name not cleared: %q", ansi.Strip(lastRow(m)))
		}
		noRequest(t, d)
	})
}

// Mouse: a saved card's ⋯ appears on hover and names that address only;
// the current endpoint is not listed as a second, unconnected daemon;
// invalid names are refused and not echoed.
func TestSidebarDaemonNameSavedMouse(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	focusLive(t, m, d, "a")
	if err := config.AddDaemonBookmark("ws://box:7777"); err != nil {
		t.Fatal(err)
	}
	if err := config.AddDaemonBookmark(m.daemonURL); err != nil {
		t.Fatal(err)
	}
	y, daemon, _, _ := footerCells(t, m)
	clickAt(t, m, daemon, y)
	g, st, rows := daemonBox(t, m)
	if st.entries() != 2 || !strings.Contains(rows[1], "2") {
		t.Fatalf("current endpoint listed twice: %+v %q", st, rows)
	}
	if strings.Contains(rows[cardRow(st, 1)], "⋯") {
		t.Fatalf("⋯ shown before hover: %q", rows[cardRow(st, 1)])
	}
	hoverBox(m, g, 4, cardRow(st, 1))
	if _, _, rows = daemonBox(t, m); !strings.Contains(rows[cardRow(st, 1)], "⋯") {
		t.Fatalf("hover did not reveal ⋯: %q", rows[cardRow(st, 1)])
	}
	clickBox(t, m, g, moreCol(st), cardRow(st, 1))
	_, st, rows = daemonBox(t, m)
	if st.more != 1 || !strings.Contains(strings.Join(rows, "\n"), "Delete") {
		t.Fatalf("saved actions %+v %q", st, rows)
	}
	clickBox(t, m, g, moreCol(st), cardRow(st, 1)+1) // Name
	if p := m.top(); p == nil || p.kind != kindInput {
		t.Fatalf("name prompt %+v", p)
	}
	typeText(t, m, "bad\u202ename")
	press(t, m, key(tea.KeyEnter))
	if p := m.top(); p == nil || p.kind != kindInput || strings.Contains(m.toast.text, "bad") {
		t.Fatalf("invalid name: %+v toast %q", p, m.toast.text)
	}
	press(t, m, key(tea.KeyEscape))
	if a, _ := config.DaemonAliases(); len(a) != 0 {
		t.Fatalf("invalid name saved: %v", a)
	}
	if st := daemonState(t, m); st.selected != 1 {
		t.Fatalf("cancel did not return to the card: %+v", st)
	}
	press(t, m, key(tea.KeyRight), key(tea.KeyEnter))
	typeText(t, m, "box")
	press(t, m, key(tea.KeyEnter))
	_, st, rows = daemonBox(t, m)
	if !strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rows[cardRow(st, 1)]), "│")), "box") || !strings.Contains(rows[cardRow(st, 1)+1], "box:7777 · needs pairing") {
		t.Fatalf("saved name not shown: %q", rows)
	}
	if m.daemonName() != "" {
		t.Fatal("naming a saved address named the current daemon")
	}
	noRequest(t, d)
}

// Delete from a saved card's ⋯ asks first; cancel keeps everything, and
// confirming removes exactly that address and its name.
func TestSidebarDaemonDelete(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	focusLive(t, m, d, "a")
	for _, u := range []string{"ws://a:1", "ws://b:1"} {
		if err := config.AddDaemonBookmark(u); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range map[string]string{"ws://a:1/ws": "A", "ws://b:1/ws": "B", m.daemonKey(): "Here"} {
		if err := config.SetDaemonAlias(k, v); err != nil {
			t.Fatal(err)
		}
	}
	m.openDaemonMenu()
	press(t, m, key(tea.KeyDown), key(tea.KeyRight), key(tea.KeyDown), key(tea.KeyEnter))
	if p := m.top(); p == nil || p.tag != "daemon-delete" || !strings.Contains(p.message, "ws://a:1") {
		t.Fatalf("confirm %+v", p)
	}
	press(t, m, key(tea.KeyEscape))
	if st := daemonState(t, m); st.entries() != 3 || st.selected != 1 {
		t.Fatalf("cancel changed the menu: %+v", st)
	}
	if saved, _ := config.DaemonBookmarks(); len(saved) != 2 {
		t.Fatalf("cancel deleted: %v", saved)
	}
	press(t, m, key(tea.KeyRight), key(tea.KeyDown), key(tea.KeyEnter))
	typeText(t, m, "y")
	saved, _ := config.DaemonBookmarks()
	aliases, _ := config.DaemonAliases()
	if len(saved) != 1 || saved[0] != "ws://b:1" || aliases["ws://a:1/ws"] != "" || aliases["ws://b:1/ws"] != "B" || aliases[m.daemonKey()] != "Here" {
		t.Fatalf("after delete %v %v", saved, aliases)
	}
	if st := daemonState(t, m); st.entries() != 2 || !strings.Contains(m.toast.text, "deleted") {
		t.Fatalf("menu after delete %+v toast %q", st, m.toast.text)
	}
	noRequest(t, d)
}

// A lost connection keeps the name and address; the card only says offline.
func TestSidebarDaemonMenuOffline(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	focusLive(t, m, d, "a")
	m.info.Hostname, m.info.Version, m.info.Protocol = "cc", "0.1.0", 1
	m.info.StartedAt = time.Now().Add(-3 * time.Hour).UnixMilli()
	m.running = []proto.SessionInfo{{Status: proto.StatusWorking}}
	if err := config.SetDaemonAlias(m.daemonKey(), "cc"); err != nil {
		t.Fatal(err)
	}
	m.loadDaemonAliases()
	url := m.daemonURL
	m.retry = 1
	m.update(wireMsg{gen: m.generation, closed: true})
	if m.daemonURL != url || m.daemonName() != "cc" || !strings.Contains(ansi.Strip(lastRow(m)), "● cc ›") {
		t.Fatalf("name lost while offline: %q", ansi.Strip(lastRow(m)))
	}
	m.openDaemonMenu()
	_, st, rows := daemonBox(t, m)
	s := strings.Join(rows, "\n")
	if !strings.Contains(rows[cardRow(st, 0)], "cc") || !strings.Contains(rows[cardRow(st, 0)+1], "offline") || strings.Contains(s, "3h") || strings.Contains(s, "running") || strings.Contains(s, "PID") {
		t.Fatalf("offline menu %q", rows)
	}
	_ = d
}

// A short terminal still fits the menu above the footer with the add button.
func TestSidebarDaemonMenuShortTerminal(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	focusLive(t, m, d, "a")
	for i := 1; i <= 10; i++ {
		if err := config.AddDaemonBookmark(fmt.Sprintf("ws://a%d:1", i)); err != nil {
			t.Fatal(err)
		}
	}
	m.update(tea.WindowSizeMsg{Width: 120, Height: 20})
	m.openDaemonMenu()
	press(t, m, key(tea.KeyUp)) // the add button
	g, st, rows := daemonBox(t, m)
	if !g.screen || g.y < 0 || g.y+g.h > m.height-1 || st.count < 1 || st.count >= st.entries() || !strings.Contains(rows[addRow(st)], "+ Add daemon") {
		t.Fatalf("short menu %+v %+v %q", g, st, rows)
	}
	noRequest(t, d)
}
