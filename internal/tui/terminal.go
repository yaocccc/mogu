package tui

import (
	"cmp"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
	"github.com/yaocccc/mogu/internal/tui/term"
)

// The shell belongs to the client, not a daemon scope or session. Its input
// and output never cross the connection, even when the user switches hosts.
type clientTerminal struct {
	shell      *term.Terminal
	open       bool
	cols, rows int
}

func (m *Model) terminalVisible() bool {
	return m.terminal.open && m.opts.DaemonLocal && m.conn != nil
}

func (m *Model) terminalPaneVisible() bool {
	return m.terminalVisible() && m.opts.TerminalMode == config.TerminalPane
}

func (m *Model) toggleTerminal() tea.Cmd {
	// Only local discovery uses the private socket. A loopback URL may be
	// the local end of an SSH tunnel and is not sufficient.
	if !m.opts.DaemonLocal || m.conn == nil {
		return m.warn(m.tr("Terminal requires a connection to the local daemon", "终端仅在连接本机 daemon 时可用"))
	}
	if m.terminal.open {
		m.terminal.open = false
		return nil
	}
	var cmd tea.Cmd
	if m.terminal.shell == nil {
		dir := cmp.Or(m.cur.cwd, m.opts.Cwd, m.opts.WorkDir)
		cols, rows := m.terminalSize()
		shell, err := term.Start(dir, cols, rows)
		if err != nil {
			return m.warn(m.tr("Cannot start terminal: ", "无法启动终端：") + line(err.Error()))
		}
		m.terminal = clientTerminal{shell: shell, cols: cols, rows: rows}
		cmd = waitTerminal(shell)
	}
	m.finishResize()
	m.hideImageHover()
	m.terminal.open = true
	return cmd
}

// CloseTerminal also runs on program shutdown, including when the shell is hidden.
func (m *Model) CloseTerminal() {
	if shell := m.terminal.shell; shell != nil {
		m.terminal = clientTerminal{}
		shell.Close()
	}
}

type terminalUpdate struct {
	shell  *term.Terminal
	exited bool
}

// One outstanding waiter per shell. While the renderer catches up, the
// capacity-one channel coalesces bursts without blocking the PTY reader.
func waitTerminal(shell *term.Terminal) tea.Cmd {
	return func() tea.Msg {
		_, ok := <-shell.Updates()
		if ok {
			time.Sleep(time.Second / 60)
		}
		return terminalUpdate{shell, !ok}
	}
}

func (m *Model) terminalUpdated(msg terminalUpdate) tea.Cmd {
	if msg.shell != m.terminal.shell {
		return nil
	}
	if msg.exited {
		m.CloseTerminal()
		return nil
	}
	return waitTerminal(msg.shell)
}

// Capture input before popup dispatch and hover tracking. An approval
// arriving while the user types in the shell must not consume their keys.
func (m *Model) terminalInput(msg tea.Msg) (tea.Cmd, bool) {
	switch v := msg.(type) {
	case tea.KeyPressMsg:
		if m.opts.Keys.Match("mogu.terminal.toggle", config.KeyChord(v)) {
			return m.toggleTerminal(), true
		}
		m.terminal.shell.Key(v)
	case tea.PasteMsg:
		m.terminal.shell.Paste(v.Content)
	case tea.MouseMsg, tea.KeyReleaseMsg:
	default:
		return nil, false
	}
	return nil, true
}

// terminalSize returns the PTY grid, excluding the floating border or
// the pane's title. A full-screen sidebar is covered, not squeezed.
func (m *Model) terminalSize() (int, int) {
	if m.opts.TerminalMode == config.TerminalPane {
		side, full := m.sideWidth(m.width, m.height)
		if full {
			side = 0
		}
		rows := m.height
		if rows >= 3 {
			rows--
		}
		return max(1, m.width-side), max(1, rows)
	}
	if m.width < 3 || m.height < 3 {
		return max(1, m.width), max(1, m.height)
	}
	return max(1, m.width*m.opts.TerminalWidth/100-2), max(1, m.height*m.opts.TerminalHeight/100-2)
}

// The sidebar can change width while the shell is hidden. Notify the
// child only when its actual grid changes, not on every redraw.
func (m *Model) syncTerminalSize() {
	cols, rows := m.terminalSize()
	t := &m.terminal
	if cols != t.cols || rows != t.rows {
		t.shell.Resize(cols, rows)
		t.cols, t.rows = cols, rows
	}
}

func (m *Model) terminalTitle() string {
	title := m.tr("Terminal", "终端")
	if key := m.keyLabel("mogu.terminal.toggle"); key != "—" {
		title += " · " + line(key) + m.tr(" hide", " 隐藏")
	}
	if m.top() != nil || m.cur.canAnswer() {
		title += m.tr(" · dialog pending", " · 有待答对话框")
	}
	return title
}

// Reserve the active session gutter and keep each shortcut hint intact.
func (m *Model) terminalHeader(cols int) string {
	th := m.opts.Theme
	width := max(0, cols-2)
	left := bold("TERMINAL", th.Accent)
	if key := m.compactKey("mogu.terminal.toggle", "ctrl+t"); key != "—" {
		hint := "  " + line(key) + m.tr(" hide", " 隐藏")
		if ansi.StringWidth(left+hint) <= width {
			left += paint(hint, th.Muted)
		}
	}
	if hint := m.tr("  ^D close", "  ^D 关闭"); ansi.StringWidth(left+hint) <= width {
		left += paint(hint, th.Muted)
	}
	return render.ActiveSessionRow(ansi.Truncate(left, width, ""), cols, th)
}

// drawTerminal copies the PTY grid into its rows and maps its cursor to
// screen coordinates without changing the application's cursor style.
func (m *Model) drawTerminal(rows []string, cols, x, y int) *tea.Cursor {
	lines, cur := m.terminal.shell.Screen()
	for i := range rows {
		rows[i] = fit(rowAt(lines, i), cols)
	}
	if cur == nil || cur.X < 0 || cur.X >= cols || cur.Y < 0 || cur.Y >= len(rows) {
		return nil
	}
	cur.X += x
	cur.Y += y
	return cur
}

func (m *Model) terminalPane() ([]string, *tea.Cursor) {
	cols, height := m.terminalSize()
	side, y := m.width-cols, m.height-height
	x := 0
	if m.sideLeft() {
		x = side
	}
	m.lay = layout{sideW: side, paneX: x, paneW: cols, mainX: x, mainW: cols}
	rows := make([]string, m.height)
	if y > 0 {
		rows[0] = m.terminalHeader(cols)
	}
	cur := m.drawTerminal(rows[y:], cols, x, y)
	if side > 0 {
		for i, s := range m.sidebarView(side, m.height) {
			if x > 0 {
				rows[i] = s + rows[i]
			} else {
				rows[i] += s
			}
		}
	}
	return rows, cur
}

func (m *Model) overlayTerminal(rows []string) *tea.Cursor {
	cols, height := m.terminalSize()
	x, y := (m.width-cols)/2, (m.height-height)/2
	box := make([]string, height+2)
	cur := m.drawTerminal(box[1:height+1], cols, x, y)
	if x > 0 && y > 0 {
		title := ansi.Truncate(m.terminalTitle(), max(0, cols-3), "")
		frames.Outline("popup", box, cols+2, true, title, m.opts.Theme)
		overlay(rows, box, x-1, y-1, m.width)
	} else {
		overlay(rows, box[1:height+1], x, y, m.width)
	}
	return cur
}
