//go:build unix

package tui

import (
	"fmt"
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
	"github.com/yaocccc/mogu/internal/view"
)

func terminalFixture(t *testing.T) (*Model, *fakeDaemon) {
	t.Helper()
	m, d := modelFixture(t)
	m.newDraft()
	m.opts.DaemonLocal = true
	m.cur.cwd = t.TempDir()
	t.Setenv("HOME", m.cur.cwd)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("ENV", "")
	t.Setenv("PS1", "shell> ")
	t.Cleanup(m.CloseTerminal)
	return m, d
}

// Pump exactly the terminal's one outstanding waiter, not drain (which
// would wait forever for more output once the shell reaches the prompt).
func waitForTerminal(t *testing.T, m *Model, cmd tea.Cmd, want string) tea.Cmd {
	t.Helper()
	timeout := time.After(4 * time.Second)
	for m.terminal.shell != nil {
		if want != "" && strings.Contains(screen(m), want) {
			return cmd
		}
		require.That(t, cmd != nil, "missing terminal waiter")
		msg := make(chan tea.Msg, 1)
		go func(c tea.Cmd) { msg <- c() }(cmd)
		select {
		case update := <-msg:
			cmd = m.update(update)
		case <-timeout:
			t.Fatalf("waiting for %q:\n%s", want, screen(m))
		}
	}
	require.That(t, want == "", "shell did not start or exited early", m.toast.text)
	return nil
}

func TestTerminalFocusAndLifecycle(t *testing.T) {
	m, d := terminalFixture(t)
	m.cur.editor.SetValue("draft")
	toggle := key('t', tea.ModCtrl)
	cmd := waitForTerminal(t, m, m.update(toggle), "shell> ")
	mustContain(t, m, "终端", "^T 隐藏")
	require.That(t, m.View().Cursor != nil)
	shell := m.terminal.shell
	m.update(toggle)
	require.That(t, !m.terminalVisible() && m.terminal.shell == shell)
	m.update(toggle)
	require.That(t, m.terminalVisible() && m.terminal.shell == shell)

	p := m.push(m.confirm("", "approval", "", func(*Model) tea.Cmd {
		t.Fatal("shell input answered an approval")
		return nil
	}))
	m.update(tea.MouseMotionMsg{X: 8, Y: 6})
	m.update(tea.MouseClickMsg{X: 0, Y: 0, Button: tea.MouseLeft})
	m.update(tea.PasteMsg{Content: `test "$HOME" = "$PWD" && printf 'local:%s' ok`})
	m.update(key(tea.KeyEnter))
	cmd = waitForTerminal(t, m, cmd, "local:ok")
	require.That(t, m.top() == p && m.cur.editor.Value() == "draft" && !m.side.pointerKnown)
	m.update(key('d', tea.ModCtrl))
	waitForTerminal(t, m, cmd, "")
	require.That(t, !m.terminalVisible() && m.top() == p && m.cur.editor.Value() == "draft")
	noRequest(t, d)
}

func TestTerminalCommandAndCustomKey(t *testing.T) {
	m, d := terminalFixture(t)
	path := filepath.Join(os.Getenv(proto.EnvStateDir), "tui.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"keybindings":{"mogu.terminal.toggle":"f12"}}`), 0600))
	_, bindings, err := config.ReadPreferences().Load()
	require.NoError(t, err)
	m.opts.Keys = bindings
	m.update(key('t', tea.ModCtrl))
	require.That(t, m.terminal.shell == nil)
	m.cur.editor.SetValue("/terminal echo nope")
	m.update(key(tea.KeyEnter))
	require.That(t, m.terminal.shell == nil && strings.Contains(m.toast.text, "/terminal"))
	m.cur.editor.SetValue("/terminal")
	waitForTerminal(t, m, m.update(key(tea.KeyEnter)), "shell> ")
	mustContain(t, m, "F12 隐藏")
	require.That(t, m.cur.editor.Value() == "")
	old := m.terminal.shell
	m.update(key(tea.KeyF12))
	require.That(t, !m.terminalVisible())
	m.CloseTerminal()
	m.update(key(tea.KeyF12))
	m.update(terminalUpdate{old, true})
	require.That(t, m.terminalVisible() && m.terminal.shell != old)
	m.sideFocus = true
	for _, size := range [][2]int{{58, 14}, {1, 1}, {3, 3}, {8, 8}, {125, 40}} {
		checkGeometry(t, m, size[0], size[1])
	}
	mustContain(t, m, "F12 隐藏")
	noRequest(t, d)
}

// The hardware cursor follows the inner application's DECSCUSR (nvim's
// insert-mode bar), offset into the floating frame.
func TestTerminalCursorShape(t *testing.T) {
	m, d := terminalFixture(t)
	cmd := waitForTerminal(t, m, m.update(key('t', tea.ModCtrl)), "shell> ")
	c := m.View().Cursor
	require.That(t, c != nil && c.Shape == tea.CursorBlock && c.Blink, c)
	m.update(tea.PasteMsg{Content: `printf '\033[6 q%s' bar`})
	m.update(key(tea.KeyEnter))
	waitForTerminal(t, m, cmd, "barshell> ")
	c = m.View().Cursor
	cols, rows := m.terminalSize()
	x, y := (m.width-cols)/2, (m.height-rows)/2
	require.That(t, c != nil && c.Shape == tea.CursorBar && !c.Blink && c.X >= x && c.X < x+cols && c.Y >= y && c.Y < y+rows, c)
	noRequest(t, d)
}

func TestTerminalPaneSettingsAndResize(t *testing.T) {
	m, d := terminalFixture(t)
	toggle := key('t', tea.ModCtrl)
	cmd := waitForTerminal(t, m, m.update(toggle), "shell> ")
	shell := m.terminal.shell
	m.update(toggle)
	changeMode := func(want string) {
		t.Helper()
		p := openTerminalSetting(t, m)
		p.selectValue("terminalMode")
		press(t, m, key(tea.KeyEnter), key(tea.KeyEscape), key(tea.KeyEscape))
		require.That(t, m.top() == nil, "settings did not close")
		mode, err := config.ReadPreferences().TerminalMode()
		require.That(t, err == nil && mode == want && m.opts.TerminalMode == want, mode, err)
	}
	checkGrid := func(rows, cols int) {
		t.Helper()
		require.That(t, m.terminal.shell == shell && m.terminalVisible())
		m.update(tea.PasteMsg{Content: `printf 'size:%s:' "$(stty size)"`})
		m.update(key(tea.KeyEnter))
		cmd = waitForTerminal(t, m, cmd, fmt.Sprintf("size:%d %d:", rows, cols))
	}
	changeMode(config.TerminalPane)
	m.cur.editor.SetValue("/terminal")
	m.update(key(tea.KeyEnter))
	checkGrid(29, 70) // 100x30, minus the 30-column sidebar and title
	m.update(toggle)
	m.resize.sidebar = 40
	m.update(toggle)
	checkGrid(29, 60)
	checkGeometry(t, m, 80, 16)
	checkGrid(15, 80)
	m.update(toggle)
	changeMode(config.TerminalFloating)
	m.update(toggle)
	checkGrid(11, 66) // back to 85% minus the border
	noRequest(t, d)
}

func TestTerminalPaneIdleDirtyTranscript(t *testing.T) {
	m, _ := terminalFixture(t)
	m.opts.TerminalMode = config.TerminalPane
	tab := m.cur
	tab.ready, tab.session = true, "test"
	tab.snapshot.Items = []view.Item{{ID: "a", Role: "assistant", Text: "before-pane"}}
	mustContain(t, m, "before-pane")
	toggle := key('t', tea.ModCtrl)
	waitForTerminal(t, m, m.update(toggle), "shell> ")
	tab.snapshot.Items[0].Text, tab.dirty = "latest-behind-pane", true
	scheduled := 0
	for range 8 {
		m.View()
		if m.ensureTick() == nil {
			break
		}
		scheduled++
		m.update(tickMsg{})
	}
	require.Thatf(t, scheduled == 0, "idle pane scheduled %d/8 frames", scheduled)
	require.That(t, tab.dirty)
	// A viewport read also needs the new layout before it can proceed.
	tab.snapshot.ItemBase = 10
	tab.deferred = &deferredIntent{historyTarget: historyTarget{index: -10}, due: time.Now()}
	m.update(tickMsg{})
	require.That(t, m.ensureTick() == nil, "covered viewport rescheduled a deferred read")
	m.update(toggle)
	mustContain(t, m, "latest-behind-pane")
	require.That(t, !tab.dirty)
}

func TestTerminalPaneReplacesEditor(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, d := terminalFixture(t)
		m.opts.SidebarRight = right
		m.opts.TerminalMode = config.TerminalPane
		m.cur.editor.SetValue("draft-to-restore")
		mustContain(t, m, "draft-to-restore")
		toggle := key('t', tea.ModCtrl)
		cmd := waitForTerminal(t, m, m.update(toggle), "shell> ")
		mustNotContain(t, m, "draft-to-restore", "⏎ 发送")
		x := 30
		if right {
			x = 0
		}
		rows := strings.Split(screen(m), "\n")
		require.That(t, m.lay.sideW == 30 && m.lay.editorRows == 0 && m.lay.detailW == 0)
		head := ansi.Strip(ansi.Cut(rows[0], x, x+70))
		require.That(t, strings.TrimRight(head, " ") == "▎ TERMINAL  ^T 隐藏  ^D 关闭", head)
		require.That(t, strings.HasPrefix(ansi.Cut(rows[1], x, x+70), "shell> "), rows[1])
		m.update(tea.PasteMsg{Content: `printf '\033[6 q%s' bar`})
		m.update(key(tea.KeyEnter))
		waitForTerminal(t, m, cmd, "barshell> ")
		c := m.View().Cursor
		require.That(t, c != nil && c.Shape == tea.CursorBar && c.X == x+10 && c.Y == 2, c)
		m.update(toggle)
		mustContain(t, m, "draft-to-restore")

		// A full-screen sidebar regains focus when the terminal closes.
		m.sideFocus = true
		checkGeometry(t, m, 58, 14)
		require.That(t, m.lay.fullSide)
		m.update(toggle)
		mustContain(t, m, "^T 隐藏  ^D 关闭")
		require.That(t, m.lay.paneW == 58 && m.lay.sideW == 0)
		checkGeometry(t, m, 58, 2)
		mustNotContain(t, m, "^T 隐藏")
		checkGeometry(t, m, 1, 1)
		checkGeometry(t, m, 58, 14)
		m.update(toggle)
		m.View()
		require.That(t, m.lay.fullSide && m.sideFocus && m.cur.editor.Value() == "draft-to-restore")
		noRequest(t, d)
	})
}

func TestTerminalRequiresConnectedLocalDaemon(t *testing.T) {
	m, d := terminalFixture(t)
	toggle := key('t', tea.ModCtrl)
	// The test daemon has a loopback TCP address, not a local discovery.
	m.opts.DaemonLocal = false
	m.update(toggle)
	require.That(t, m.terminal.shell == nil && strings.Contains(m.toast.text, "本机"))
	m.cur.editor.SetValue("/terminal")
	m.update(key(tea.KeyEnter))
	require.That(t, m.terminal.shell == nil && m.cur.editor.Value() == "")
	m.opts.DaemonLocal = true
	waitForTerminal(t, m, m.update(toggle), "shell> ")
	m.opts.DaemonLocal = false
	m.update(toggle)
	mustNotContain(t, m, "shell> ")
	m.opts.DaemonLocal = true
	m.dropConnection()
	m.update(toggle)
	require.That(t, !m.terminal.open && !m.terminalVisible())
	noRequest(t, d)
}

// The terminal size rows step with Enter (wrapping) and [ ] (clamped),
// save both percentages and resize a running shell in place.
func TestSettingTerminalSize(t *testing.T) {
	m, d := terminalFixture(t)
	checkSize := func(w, h int) {
		t.Helper()
		gw, gh, err := config.ReadPreferences().TerminalSize()
		require.That(t, m.opts.TerminalWidth == w && m.opts.TerminalHeight == h && gw == w && gh == h && err == nil, m.opts.TerminalWidth, m.opts.TerminalHeight, gw, gh, err)
	}
	require.That(t, m.opts.TerminalWidth == config.DefaultTerminalPercent && m.opts.TerminalHeight == config.DefaultTerminalPercent)
	cmd := waitForTerminal(t, m, m.update(key('t', tea.ModCtrl)), "shell> ")
	shell := m.terminal.shell
	m.update(key('t', tea.ModCtrl))
	p := openTerminalSetting(t, m)
	p.selectValue("terminalWidth")
	press(t, m, key(tea.KeyEnter), key(tea.KeyEnter))
	checkSize(95, 85)
	// tui.json permits any integer percentage, not just multiples of five.
	m.opts.TerminalWidth = 98
	press(t, m, key(tea.KeyEnter))
	checkSize(100, 85)
	press(t, m, key(tea.KeyEnter))
	checkSize(40, 85)
	press(t, m, key('['))
	checkSize(40, 85)
	p.selectValue("terminalHeight")
	press(t, m, key(']'), key(']'), key(']'), key(']'))
	checkSize(40, 100)
	press(t, m, key('['))
	checkSize(40, 95)
	require.That(t, m.top() == p && len(m.modals) == 1, "settings did not stay open")
	o, _ := p.chosen()
	require.Thatf(t, o.value == "terminalHeight" && o.detail == "95%", "row %+v", o)
	rows, _ := m.renderPopup(p, 92, 30)
	require.That(t, strings.Contains(ansi.Strip(strings.Join(rows, "\n")), "[ ] -/+5%"), "missing adjust hint")

	// The running shell sees the new grid without restarting.
	press(t, m, key(tea.KeyEscape), key(tea.KeyEscape))
	require.That(t, m.top() == nil, "settings did not close")
	cols, height := m.terminalSize()
	require.That(t, cols == m.width*40/100-2 && height == m.height*95/100-2, cols, height)
	m.update(key('t', tea.ModCtrl))
	require.That(t, m.terminalVisible() && m.terminal.shell == shell)
	m.update(tea.PasteMsg{Content: `printf 'size:%s:' "$(stty size)"`})
	m.update(key(tea.KeyEnter))
	waitForTerminal(t, m, cmd, fmt.Sprintf("size:%d %d:", height, cols))

	// [ ] do nothing on the main list; they adjust only inside the page,
	// also after visiting another subpage.
	m.update(key('t', tea.ModCtrl))
	p = openSetting(t, m)
	p.selectValue("terminal")
	press(t, m, key(']'))
	checkSize(40, 95)
	p.selectValue("dashboard")
	press(t, m, key(tea.KeyEnter), key(tea.KeyEscape))
	p = openTerminalSetting(t, m)
	p.selectValue("terminalWidth")
	press(t, m, key(']'))
	checkSize(45, 95)
	noRequest(t, d)
}

func TestTerminalPaneHeaderPriority(t *testing.T) {
	m, _ := terminalFixture(t)
	head := func(cols int) string {
		s := m.terminalHeader(cols)
		require.That(t, ansi.StringWidth(s) == cols, s)
		require.That(t, strings.Contains(s, "\x1b[48;") && strings.HasSuffix(s, "\x1b[49m"), s)
		return strings.TrimRight(ansi.Strip(s), " ")
	}
	const full = "▎ TERMINAL  ^T 隐藏  ^D 关闭"
	require.That(t, head(28) == full, head(28))
	require.That(t, head(27) == "▎ TERMINAL  ^T 隐藏", head(27))
	require.That(t, head(18) == "▎ TERMINAL", head(18))
	m.modals = append(m.modals, &popup{})
	require.That(t, head(40) == full, head(40))
	require.That(t, head(1) == "▎", head(1))
}
