package tui

import (
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestNewSessionLayoutNeverOverflows(t *testing.T) {
	m, _ := modelFixture(t)
	m.setLanguage("zh")
	step := 7
	if os.Getenv("MOGU_STRESS") == "1" {
		step = 1
	}
	for _, height := range []int{1, 7, 12, 24, 40} {
		for width := 1; width <= 140; width += step {
			checkGeometry(t, m, width, height)
		}
	}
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
	mustContain(t, m, "▄████▄", "project ⌄")
}

func TestNewSessionFirstInput(t *testing.T) {
	m, d := modelFixture(t)
	if !m.cur.unlisted() || m.View().Cursor == nil {
		t.Fatal("new session needs composer cursor")
	}
	typeText(t, m, "Hi")
	if !m.cur.unlisted() || m.cur.editor.Value() != "Hi" {
		t.Fatal("typing did not enter draft exactly once")
	}
	press(t, m, key('n', tea.ModCtrl))
	if m.cur.editor.Value() != "Hi" {
		t.Fatal("lost draft")
	}
	noRequest(t, d)
}

func TestTabKeepsDraftFocus(t *testing.T) {
	for name, width := range map[string]int{"wide": 120, "narrow": 50} {
		t.Run(name, func(t *testing.T) {
			m, d := modelFixture(t)
			m.update(tea.WindowSizeMsg{Width: width, Height: 36})
			press(t, m, key(tea.KeyTab))
			require.That(t, m.cur.unlisted() && !m.sideFocus && m.View().Cursor != nil)
			typeText(t, m, "keep")
			draft := m.cur
			press(t, m, key(tea.KeyTab))
			require.That(t, !m.sideFocus && m.View().Cursor != nil && draft.editor.Value() == "keep")
			press(t, m, key('n', tea.ModCtrl))
			require.That(t, m.cur == draft && draft.editor.Value() == "keep")
			press(t, m, key('u', tea.ModCtrl))
			typeText(t, m, "/mo")
			press(t, m, key(tea.KeyTab))
			require.That(t, !m.sideFocus && draft.editor.Value() == "/model ", draft.editor.Value())
			noRequest(t, d)
		})
	}
}

func TestNewSessionShortcut(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	_, l := sideLayout(m)
	rows := rowsOf(m)
	require.That(t, strings.Contains(rows[l.NewRow], "^N"), rows[l.NewRow])
	typeText(t, m, "keep!")
	press(t, m, key(tea.KeyBackspace))
	require.That(t, m.cur.unlisted() && m.cur.editor.Value() == "keep")
	press(t, m, key('n', tea.ModCtrl))
	require.That(t, m.cur.unlisted() && m.cur.editor.Value() == "keep")
	bindSidebarTab(t, m)
	press(t, m, key(tea.KeyTab), key('n', tea.ModCtrl))
	require.That(t, m.cur.unlisted() && !m.sideFocus)
	noRequest(t, d)
}

func TestNewSessionNavigationAndDraft(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	mustContain(t, m, editorPlaceholder, "/project", "+ New session")
	_, l := sideLayout(m)
	x, width := m.sideContent()
	require.That(t, l.HistoryStart > l.NewRow && l.NewRow > l.DaemonRow)
	for _, cell := range [][2]int{{x, l.NewRow - 1}, {x - 1, l.NewRow}, {x, l.NewRow}, {x + width - 1, l.NewRow}} {
		require.That(t, m.pointerShapeAt(cell[0], cell[1]) == pointerHand)
		clickAt(t, m, cell[0], cell[1])
		require.That(t, m.top() == nil)
		require.That(t, m.cur.unlisted() && len(m.tabs) == 1 && !m.sideFocus)
		mustContain(t, m, "/project", "project ⌄")
	}
	bindSidebarTab(t, m)
	press(t, m, key(tea.KeyTab), key(tea.KeyEnter))
	require.That(t, m.cur.unlisted() && !m.sideFocus)
	press(t, m, key(tea.KeyTab), key('x'))
	drain(t, m, m.update(tea.PasteMsg{Content: "ignored"}))
	require.That(t, m.cur.unlisted() && m.cur.editor.Value() == "" && m.sideFocus)
	press(t, m, key(tea.KeyEscape))
	drain(t, m, m.update(tea.PasteMsg{Content: "界🙂\nsecond"}))
	draft := m.cur
	require.That(t, draft.unlisted() && draft.editor.Value() == "界🙂\nsecond", draft.editor.Value())
	mustContain(t, m, "▄████▄", "project ⌄")
	press(t, m, key('n', tea.ModCtrl))
	typeText(t, m, "!")
	require.That(t, m.cur == draft && draft.editor.Value() == "界🙂\nsecond!", draft.editor.Value())
	drain(t, m, m.update(tea.PasteMsg{Content: "/new"}))
	require.That(t, m.cur == draft && draft.unlisted() && draft.editor.Value() == "界🙂\nsecond!/new" && len(m.tabs) == 1)
	noRequest(t, d)
	_, l = sideLayout(m)
	clickAt(t, m, x, l.UsageRow)
	require.That(t, m.top() != nil && m.top().tag == "setting")
	press(t, m, key(tea.KeyEscape))
	press(t, m, key('r', tea.ModCtrl))
	require.That(t, m.top() != nil && m.cur.unlisted())
	drain(t, m, m.update(tea.PasteMsg{Content: "filter"}))
	require.That(t, m.cur.unlisted() && draft.editor.Value() == "界🙂\nsecond!/new")
}

func TestNewSessionKeepsWork(t *testing.T) {
	m, d := wideFixture(t)
	typeText(t, m, "saved")
	draft := m.cur
	live := focusLive(t, m, d, "live")
	patchMeta(t, m, "live", func(meta *proto.SessionMeta) { meta.Busy = true })
	typeText(t, m, "unsent")
	_, l := sideLayout(m)
	x, _ := m.sideContent()
	clickAt(t, m, x, l.NewRow)
	require.That(t, m.cur.unlisted() && m.byHandle("live") == live && live.meta().Busy && live.editor.Value() == "unsent")
	press(t, m, key('n', tea.ModCtrl))
	require.That(t, m.cur == draft && draft.editor.Value() == "saved")
	noRequest(t, d)
	m.setProject("/elsewhere")
	typeText(t, m, "other")
	require.That(t, m.cur.cwd == "/elsewhere" && m.cur.editor.Value() == "savedother", m.cur.editor.Value())
	m.setProject("/project")
	require.That(t, m.cur == draft && draft.editor.Value() == "savedother")
}

func TestNewSessionSlashFromLive(t *testing.T) {
	m, d := wideFixture(t)
	live := focusLive(t, m, d, "live")
	press(t, m, key('h', tea.ModCtrl))
	require.That(t, m.cur == live)
	typeText(t, m, "/new")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.cur.unlisted() && m.byHandle("live") == live && len(m.listedTabs()) == 1)
	drain(t, m, m.update(tea.PasteMsg{Content: "first paste"}))
	require.That(t, m.cur.unlisted() && m.cur.editor.Value() == "first paste" && live.editor.Value() == "")
	noRequest(t, d)
}
