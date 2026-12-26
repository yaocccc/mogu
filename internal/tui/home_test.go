package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestHomeFirstInput(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	if !m.showDashboard(m.cur) || m.View().Cursor != nil {
		t.Fatal("fresh Home should not show a composer cursor")
	}
	typeText(t, m, "Hi")
	if m.showDashboard(m.cur) || m.cur.editor.Value() != "Hi" {
		t.Fatal("typing did not enter draft exactly once")
	}
	press(t, m, key('n', tea.ModCtrl))
	if m.cur.editor.Value() != "Hi" {
		t.Fatal("lost draft")
	}
	noQueuedRequest(t, d)
}

func TestTabKeepsHomeAndDraftFocus(t *testing.T) {
	t.Parallel()
	for name, width := range map[string]int{"wide": 120, "narrow": 50} {
		t.Run(name, func(t *testing.T) {
			m, d := modelFixture(t)
			m.update(tea.WindowSizeMsg{Width: width, Height: 36})
			press(t, m, key(tea.KeyTab))
			require.That(t, m.showDashboard(m.cur) && !m.sideFocus && m.View().Cursor == nil)
			typeText(t, m, "keep")
			draft := m.cur
			press(t, m, key(tea.KeyTab))
			require.That(t, !m.sideFocus && m.View().Cursor != nil && draft.editor.Value() == "keep")
			press(t, m, key('h', tea.ModCtrl))
			require.That(t, m.showDashboard(m.cur) && !m.sideFocus)
			press(t, m, key('n', tea.ModCtrl))
			require.That(t, m.cur == draft && draft.editor.Value() == "keep")
			press(t, m, key('u', tea.ModCtrl))
			typeText(t, m, "/mo")
			press(t, m, key(tea.KeyTab))
			require.That(t, !m.sideFocus && draft.editor.Value() == "/model ", draft.editor.Value())
			noQueuedRequest(t, d)
		})
	}
}

func TestHomeShortcut(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	m.setLanguage("en")
	_, l := sideLayout(m)
	rows := rowsOf(m)
	n, h := strings.Index(rows[l.NewRow], "^N"), strings.Index(rows[l.HomeRow], "^H")
	require.That(t, n >= 0 && h >= 0, rows[l.NewRow], rows[l.HomeRow])
	require.That(t, ansi.StringWidth(rows[l.NewRow][:n]) == ansi.StringWidth(rows[l.HomeRow][:h]))
	typeText(t, m, "keep!")
	press(t, m, key(tea.KeyBackspace))
	require.That(t, !m.showDashboard(m.cur) && m.cur.editor.Value() == "keep")
	press(t, m, key('h', tea.ModCtrl))
	require.That(t, m.showDashboard(m.cur) && m.View().Cursor == nil)
	press(t, m, key('n', tea.ModCtrl))
	require.That(t, !m.showDashboard(m.cur) && m.cur.editor.Value() == "keep")
	bindSidebarTab(t, m)
	press(t, m, key(tea.KeyTab), key('h', tea.ModCtrl))
	require.That(t, m.showDashboard(m.cur) && !m.sideFocus)
	noQueuedRequest(t, d)
}

func TestHomeNavigationAndDraft(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	m.setLanguage("en")
	mustContain(t, m, "Type to start", "^R", "/ Commands", "+ New session", "Home")
	_, l := sideLayout(m)
	x, width := m.sideContent()
	require.That(t, l.HomeRow == l.NewRow+1 && l.NewRow > l.ProjectRow+1)
	for _, cell := range [][2]int{{x, l.NewRow - 1}, {x - 1, l.NewRow}, {x, l.NewRow}, {x + width - 1, l.NewRow}} {
		require.That(t, m.pointerShapeAt(cell[0], cell[1]) == pointerHand)
		clickAt(t, m, cell[0], cell[1])
		require.That(t, m.top() == nil)
		require.That(t, !m.showDashboard(m.cur) && m.cur.unlisted() && len(m.tabs) == 1)
		mustContain(t, m, "▄████▄", "project", "/project")
		clickAt(t, m, cell[0], l.HomeRow)
		require.That(t, m.showDashboard(m.cur) && !m.sideFocus)
	}
	bindSidebarTab(t, m)
	press(t, m, key(tea.KeyTab), key(tea.KeyUp), key(tea.KeyEnter))
	require.That(t, !m.showDashboard(m.cur) && !m.sideFocus)
	press(t, m, key(tea.KeyTab), key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, m.showDashboard(m.cur) && !m.sideFocus)
	typeText(t, m, "/home")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.showDashboard(m.cur))
	press(t, m, key(tea.KeyTab), key('x'))
	drain(t, m, m.update(tea.PasteMsg{Content: "ignored"}))
	require.That(t, m.showDashboard(m.cur) && m.cur.editor.Value() == "" && m.sideFocus)
	press(t, m, key(tea.KeyEscape))
	drain(t, m, m.update(tea.PasteMsg{Content: "界🙂\nsecond"}))
	draft := m.cur
	require.That(t, !m.showDashboard(draft) && draft.editor.Value() == "界🙂\nsecond", draft.editor.Value())
	mustNotContain(t, m, "▄████▄")
	drain(t, m, m.goHome())
	press(t, m, key(tea.KeyEnter))
	typeText(t, m, "!")
	require.That(t, m.cur == draft && draft.editor.Value() == "界🙂\nsecond!", draft.editor.Value())
	drain(t, m, m.goHome())
	typeText(t, m, "/new")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.cur == draft && !m.showDashboard(draft) && draft.editor.Value() == "界🙂\nsecond!")
	noQueuedRequest(t, d)
	_, l = sideLayout(m)
	clickAt(t, m, x+width-1, l.UsageRow)
	require.That(t, m.top() != nil && m.top().tag == "setting")
	press(t, m, key(tea.KeyEscape))
	drain(t, m, m.goHome())
	press(t, m, key('r', tea.ModCtrl))
	require.That(t, m.top() != nil && m.showDashboard(m.cur))
	drain(t, m, m.update(tea.PasteMsg{Content: "filter"}))
	require.That(t, m.showDashboard(m.cur) && draft.editor.Value() == "界🙂\nsecond!")
}

func TestHomeKeepsWork(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	typeText(t, m, "saved")
	draft := m.cur
	live := focusLive(t, m, d, "live")
	patchMeta(t, m, "live", func(meta *proto.SessionMeta) { meta.Busy = true })
	typeText(t, m, "unsent")
	_, l := sideLayout(m)
	x, _ := m.sideContent()
	clickAt(t, m, x, l.HomeRow)
	require.That(t, m.showDashboard(m.cur) && m.byHandle("live") == live && live.meta().Busy && live.editor.Value() == "unsent")
	press(t, m, key('n', tea.ModCtrl))
	require.That(t, m.cur == draft && draft.editor.Value() == "saved")
	noQueuedRequest(t, d)
	drain(t, m, m.goHome())
	m.setProject("/elsewhere")
	typeText(t, m, "other")
	require.That(t, m.cur.cwd == "/elsewhere" && m.cur.editor.Value() == "savedother", m.cur.editor.Value())
	m.setProject("/project")
	require.That(t, m.cur == draft && draft.editor.Value() == "savedother")
}

func TestHomeSlashFromLive(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	live := focusLive(t, m, d, "live")
	typeText(t, m, "/home")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.showDashboard(m.cur) && m.cur.unlisted() && m.byHandle("live") == live && len(m.listedTabs()) == 1)
	drain(t, m, m.update(tea.PasteMsg{Content: "first paste"}))
	require.That(t, !m.showDashboard(m.cur) && m.cur.editor.Value() == "first paste" && live.editor.Value() == "")
	noQueuedRequest(t, d)
}

func TestDraftCompact(t *testing.T) {
	t.Parallel()
	m, _ := modelFixture(t)
	m.sideHidden = true
	press(t, m, key('n', tea.ModCtrl))
	for _, h := range []int{9, 12, 30} {
		checkGeometry(t, m, 52, h)
		s := screen(m)
		require.That(t, strings.Contains(s, "project") && strings.Contains(s, "▄████▄") == (h == 30), s)
		if h == 30 {
			require.That(t, strings.Contains(s, strings.Repeat(" ", (52-len("project")-2)/2)+"project ⌄"), s)
		}
	}
	typeText(t, m, "x")
	mustContain(t, m, "project")
	mustNotContain(t, m, "▄████▄")
}
