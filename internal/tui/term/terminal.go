// Package term runs a local interactive shell in a virtual terminal.
package term

import (
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/cvt"
	"github.com/creack/pty"
)

// Terminal owns one shell and its PTY. A single lock keeps the rendered
// screen, cursor and dimensions in sync while output arrives.
type Terminal struct {
	mu      sync.Mutex
	emu     *cvt.Emulator
	tty     *os.File
	shell   *os.Process
	updates chan struct{}
	done    chan struct{}
}

func size(cols, rows int) *pty.Winsize {
	return &pty.Winsize{Cols: uint16(max(1, cols)), Rows: uint16(max(1, rows))}
}

func Start(dir string, cols, rows int) (*Terminal, error) {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	cmd := exec.Command(shell)
	cmd.Dir = dir
	// Environ computes PWD from Dir on Unix.
	cmd.Env = append(cmd.Environ(), "TERM=xterm-256color")
	ws := size(cols, rows)
	tty, err := pty.StartWithSize(cmd, ws)
	if err != nil {
		return nil, err
	}
	tty, err = pollable(tty)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}

	emu := cvt.NewEmulator(int(ws.Cols), int(ws.Rows))
	// The overlay only displays the live screen. Zero selects cvt's 10k default.
	emu.SetScrollbackSize(1)
	// Render only cell text and styles, not embedded OSC 8 links.
	emu.RegisterOscHandler(8, func([]byte) bool { return true })
	t := &Terminal{
		emu: emu, tty: tty, shell: cmd.Process,
		updates: make(chan struct{}, 1), done: make(chan struct{}),
	}
	go t.input()
	go t.output()
	go func() {
		_ = cmd.Wait()
		t.disconnect()
		close(t.done)
	}()
	return t, nil
}

// Updates coalesces screen changes and closes when the PTY goes away.
func (t *Terminal) Updates() <-chan struct{} { return t.updates }

func notify(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (t *Terminal) output() {
	defer close(t.updates)
	buf := make([]byte, 8192)
	for {
		n, err := t.tty.Read(buf)
		if n > 0 {
			t.mu.Lock()
			_, _ = t.emu.Write(buf[:n])
			t.mu.Unlock()
			notify(t.updates)
		}
		if err != nil {
			return
		}
	}
}

// cvt sends both keystrokes and query replies through a synchronous pipe.
// Drain it independently of PTY writes: a child that stops reading (e.g.
// during a large paste) must not block the UI or its own output.
func (t *Terminal) input() {
	var mu sync.Mutex
	var pending []byte
	ready := make(chan struct{}, 1)
	go func() {
		for range ready {
			mu.Lock()
			data := pending
			pending = nil
			mu.Unlock()
			if _, err := t.tty.Write(data); err != nil {
				t.disconnect()
				return
			}
		}
	}()
	defer close(ready)
	buf := make([]byte, 8192)
	for {
		n, err := t.emu.Read(buf)
		if err != nil {
			return
		}
		mu.Lock()
		// Bound memory if a child continually requests replies but never
		// reads them. Do not silently drop bytes from shell commands.
		if len(pending)+n > 16<<20 {
			mu.Unlock()
			t.disconnect()
			return
		}
		pending = append(pending, buf[:n]...)
		mu.Unlock()
		notify(ready)
	}
}

func (t *Terminal) Key(k tea.KeyPressMsg) {
	// cvt compares special keys by value, including lock and repeat flags.
	k.Mod &^= tea.ModCapsLock | tea.ModNumLock | tea.ModScrollLock
	k.IsRepeat = false
	t.mu.Lock()
	defer t.mu.Unlock()
	t.emu.SendKey(cvt.KeyPressEvent(k))
}

func (t *Terminal) Paste(s string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.emu.Paste(s)
}

func (t *Terminal) Resize(cols, rows int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	ws := size(cols, rows)
	if pty.Setsize(t.tty, ws) == nil {
		t.emu.Resize(int(ws.Cols), int(ws.Rows))
	}
}

// Screen returns the rendered rows and the cursor relative to the grid,
// including the shape and blink set by the application (DECSCUSR), or nil
// when the cursor is hidden.
func (t *Terminal) Screen() (lines []string, cur *tea.Cursor) {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines = strings.Split(t.emu.Render(), "\n")
	if t.emu.CursorHidden() {
		return lines, nil
	}
	pos := t.emu.CursorPosition()
	cur = tea.NewCursor(pos.X, pos.Y)
	style, blink := t.emu.CursorStyle()
	// cvt and Bubble Tea order the shapes identically.
	cur.Shape, cur.Blink = tea.CursorShape(style), blink
	return lines, cur
}

func (t *Terminal) disconnect() {
	// Close the pipe before taking mu: a query or paste may be writing it.
	_ = t.emu.Close()
	t.mu.Lock()
	defer t.mu.Unlock()
	_ = t.tty.Close()
}

// Close hangs up the controlling terminal. A shell that ignores SIGHUP
// cannot hold up TUI shutdown; its Wait goroutine still reaps it.
func (t *Terminal) Close() {
	t.disconnect()
	timer := time.NewTimer(150 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-t.done:
	case <-timer.C:
		_ = t.shell.Kill()
	}
}
