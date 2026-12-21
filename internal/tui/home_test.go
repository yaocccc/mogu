package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/render"
)

func TestHomeFirstInput(t *testing.T) {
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
	noRequest(t, d)
}

func TestHomeNavigationAndDraft(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	mustContain(t, m, "Type to start", "Ctrl+R", "/ Commands", "Ctrl+N", "Home")
	_, l := sideLayout(m)
	x, width := m.sideContent()
	require.That(t, l.HomeRow == l.NewRow+2 && l.NewRow > l.ProjectRow+1)
	for _, y := range []int{l.NewRow - 1, l.NewRow, l.NewRow + 1} {
		require.That(t, m.pointerShapeAt(x, y) == pointerHand)
		clickAt(t, m, x, y)
		require.That(t, !m.showDashboard(m.cur) && m.cur.explicit && len(m.tabs) == 1)
		mustContain(t, m, "▄████▄", "project", "/project")
		clickAt(t, m, x, l.HomeRow)
		require.That(t, m.showDashboard(m.cur) && !m.sideFocus)
	}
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
	noRequest(t, d)
	_, l = sideLayout(m)
	clickAt(t, m, x+render.SidebarMoreStart(width), l.NewRow)
	require.That(t, m.top() != nil && m.top().tag == "setting")
	press(t, m, key(tea.KeyEscape))
	drain(t, m, m.goHome())
	press(t, m, key('r', tea.ModCtrl))
	require.That(t, m.top() != nil && m.showDashboard(m.cur))
	drain(t, m, m.update(tea.PasteMsg{Content: "filter"}))
	require.That(t, m.showDashboard(m.cur) && draft.editor.Value() == "界🙂\nsecond!")
}

func TestHomeKeepsWork(t *testing.T) {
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
	noRequest(t, d)
	drain(t, m, m.goHome())
	m.setProject("/elsewhere")
	typeText(t, m, "other")
	require.That(t, m.cur.cwd == "/elsewhere" && m.cur.editor.Value() == "other", m.cur.editor.Value())
	m.setProject("/project")
	require.That(t, m.cur == draft && draft.editor.Value() == "saved")
}

func TestHomeSlashFromLive(t *testing.T) {
	m, d := wideFixture(t)
	live := focusLive(t, m, d, "live")
	typeText(t, m, "/home")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.showDashboard(m.cur) && m.cur.unlisted() && m.byHandle("live") == live && len(m.listedTabs()) == 1)
	drain(t, m, m.update(tea.PasteMsg{Content: "first paste"}))
	require.That(t, !m.showDashboard(m.cur) && m.cur.editor.Value() == "first paste" && live.editor.Value() == "")
	noRequest(t, d)
}

func TestDraftCompact(t *testing.T) {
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
