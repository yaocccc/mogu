//go:build unix

package term

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/require"
)

func testShell(t *testing.T) *Terminal {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("ENV", "")
	t.Setenv("PS1", "ready> ")
	term, err := Start(dir, 80, 10)
	require.NoError(t, err)
	t.Cleanup(term.Close)
	waitFor(t, term, "ready>")
	return term
}

func waitFor(t *testing.T, term *Terminal, want string) string {
	t.Helper()
	timer := time.NewTimer(4 * time.Second)
	defer timer.Stop()
	for {
		lines, _ := term.Screen()
		text := strings.Join(lines, "\n")
		if strings.Contains(text, want) {
			return text
		}
		select {
		case _, ok := <-term.Updates():
			require.That(t, ok, "unexpected exit", text)
		case <-timer.C:
			t.Fatalf("waiting for %q: %q", want, text)
		}
	}
}

func run(term *Terminal, cmd string) {
	term.Paste(cmd)
	term.Key(tea.KeyPressMsg{Code: tea.KeyEnter})
}

func TestInteractiveShell(t *testing.T) {
	term := testShell(t)
	require.That(t, cap(term.Updates()) == 1)
	term.Resize(73, 12)
	term.Paste(`test "$PWD" = "$HOME" && printf '%s:%s:' "$TERM" "$(stty size)" && echo `)
	term.Key(tea.KeyPressMsg{Code: '好', Text: "好"})
	term.Key(tea.KeyPressMsg{Code: tea.KeyEnter})
	waitFor(t, term, "xterm-256color:12 73:好")
	run(term, "exit")
	timeout := time.After(4 * time.Second)
	for {
		select {
		case _, ok := <-term.Updates():
			if !ok {
				return
			}
		case <-timeout:
			t.Fatal("updates not closed after shell exit")
		}
	}
}

func TestQueryAndControlKey(t *testing.T) {
	term := testShell(t)
	// Query the cursor in raw mode, then wait for Ctrl+C as a literal byte.
	run(term, `stty raw -echo; printf '\033[2J\033[H\033[6n'; `+
		`[ "$(dd bs=1 count=6 2>/dev/null)" = "$(printf '\033[1;1R')" ] && printf 'reply:%s' ok; `+
		`[ "$(dd bs=1 count=1 2>/dev/null)" = "$(printf '\003')" ] && `+
		`printf '\033[2J\033[H\033[?25l\033]52;c;dGVzdA==\007\033]8;;file:///private\007ctrl:%s\033]8;;\007' ok; read hold`)
	waitFor(t, term, "reply:ok")
	term.Key(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl | tea.ModNumLock, IsRepeat: true})
	text := waitFor(t, term, "ctrl:ok")
	require.That(t, !strings.Contains(text, "\x1b]"), text)
	lines, cur := term.Screen()
	require.That(t, len(lines) == 10 && cur == nil, lines, cur)
}

// Applications such as nvim switch the cursor shape with DECSCUSR; the
// snapshot carries it so the outer renderer can reproduce it.
func TestCursorStyle(t *testing.T) {
	term := testShell(t)
	_, cur := term.Screen()
	require.That(t, cur != nil && cur.Shape == tea.CursorBlock && cur.Blink, cur)
	for _, c := range []struct {
		n     int
		shape tea.CursorShape
		blink bool
	}{{6, tea.CursorBar, false}, {3, tea.CursorUnderline, true}, {2, tea.CursorBlock, false}, {5, tea.CursorBar, true}} {
		mark := fmt.Sprintf("style%d", c.n)
		run(term, fmt.Sprintf(`printf '\033[%d q%%s' %s`, c.n, mark))
		waitFor(t, term, mark+"ready>")
		_, cur = term.Screen()
		require.That(t, cur != nil && cur.Shape == c.shape && cur.Blink == c.blink && cur.Y >= 0, c.n, cur)
	}
}

func TestCloseWithBlockedInput(t *testing.T) {
	term := testShell(t)
	run(term, `trap '' HUP; stty raw -echo; printf 'blocked:%s' yes; exec sleep 10`)
	waitFor(t, term, "blocked:yes")
	finished := make(chan struct{})
	go func() {
		term.Paste(strings.Repeat("x", 256<<10))
		term.Resize(60, 8)
		term.Screen()
		term.Close()
		term.Close()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("unread shell input blocked terminal")
	}
	select {
	case <-term.done:
	case <-time.After(time.Second):
		t.Fatal("shell not reaped")
	}
}
