package tui

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

const (
	testCredential             = "mogu_dev_AAAAAAAAAAAAAAAAAAAAAAAA"
	testPairInvite             = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmn-_0"
	testPairInviteHTTP         = "httpABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijkl0"
	testPairInviteNonCanonical = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmn-_1"
)

var testPairInvite2 = base64.RawURLEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))

// wideEnglishFixture is a wide English model focused on live session "a".
func wideEnglishFixture(t *testing.T) (*Model, *fakeDaemon) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	focusLive(t, m, d, "a")
	return m, d
}

// pairForm is the open pairing form.
func pairForm(t *testing.T, m *Model) *daemonPairForm {
	t.Helper()
	p := m.top()
	require.Thatf(t, p != nil && p.tag == pairTag, "no pairing form: %+v", p)
	return p.stash.(*daemonPairForm)
}

// pairCall records one PairDaemon call of a fake.
type pairCall struct {
	ctx                    context.Context
	address, invite, label string
}

// fakePair calls onPending with check (unless empty), then waits for result
// (or ctx when wait is set) and returns it. Calls are reported on calls.
func fakePair(calls chan<- pairCall, check string, result <-chan error) pairFunc {
	return func(ctx context.Context, address, invite, label string, onPending func(string)) (string, error) {
		calls <- pairCall{ctx, address, invite, label}
		if check != "" {
			onPending(check)
		}
		if result == nil {
			return testCredential, nil
		}
		if err := <-result; err != nil {
			return "", err
		}
		return testCredential, nil // even after a cancel: the form must drop it
	}
}

// nextPair waits for the next event of the running attempt and applies it.
func nextPair(t *testing.T, m *Model, f *daemonPairForm) {
	t.Helper()
	select {
	case ev := <-f.events:
		drain(t, m, m.update(ev))
	case <-time.After(2 * time.Second):
		t.Fatal("no pairing event")
	}
}

func steppedPairing(m *Model) { m.pairWait = func(<-chan pairEvent) tea.Cmd { return nil } }

func TestSplitInvite(t *testing.T) {
	for _, tc := range []struct{ in, addr, pin string }{
		{"wss://box.example/ws", "wss://box.example/ws", ""},
		{"  wss://box.example/ws#pin=" + testPairInvite + " ", "wss://box.example/ws", testPairInvite},
		{"ws://127.0.0.1:8765/ws?pin=" + testPairInvite, "ws://127.0.0.1:8765/ws", testPairInvite},
		{"http://192.168.1.5:9876/#pin=" + testPairInvite, "ws://192.168.1.5:9876/ws", testPairInvite},
		{"https://[2001:db8::1]:8443/#pin=" + testPairInvite2, "wss://[2001:db8::1]:8443/ws", testPairInvite2},
		{"https://web/#pin=" + testPairInvite, "wss://web/ws", testPairInvite},
		{"https://web.example/app/#daemon=wss%3A%2F%2Fbox.example%2Fws&pin=" + testPairInvite2, "wss://box.example/ws", testPairInvite2},
	} {
		addr, pin, ok := splitInvite(tc.in)
		require.Thatf(t, ok && addr == tc.addr && pin == tc.pin, "%q: %q %q %v", tc.in, addr, pin, ok)
	}
	for _, bad := range []string{
		"wss://box/ws?token=x",
		"wss://box/ws#pin=123",
		"wss://box/ws#pin=1234567",
		"wss://box/ws#pin=" + testPairInvite[:42],
		"wss://box/ws#pin=" + testPairInvite + "A",
		"wss://box/ws#pin=" + testPairInvite + "=",
		"wss://box/ws#pin=" + testPairInviteNonCanonical,
		"wss://box/ws#pin=ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmn+/0",
		"wss://box/ws?pin=" + testPairInvite + "#pin=" + testPairInvite,
		"wss://box/ws#daemon=wss://other/ws&pin=" + testPairInvite,
		"https://web/?pin=" + testPairInvite2 + "#daemon=wss://box/ws&pin=" + testPairInvite,
		"wss://u:p@box/ws#pin=" + testPairInvite,
		"https://web/?daemon=wss://box/ws&pin=" + testPairInvite,
		"https://web/#daemon=http%3A%2F%2Fbox&pin=" + testPairInvite,
		"https://web/#daemon=wss%3A%2F%2Fbox%3Fx%3D1&pin=" + testPairInvite,
		"wss://box/ws?pin=" + testPairInvite + "&x=1",
		"https://web/app/#pin=" + testPairInvite,
		"https://web/?x=1#pin=" + testPairInvite,
		"https://web/#pin=1234567",
		"https://web/#pin=" + testPairInviteNonCanonical,
		"https://web/#pin=" + testPairInvite + "&pin=" + testPairInvite2,
		"https://web/#pin=" + testPairInvite + "&x=1",
		"https:///#pin=" + testPairInvite,
		"https://user@web/#pin=" + testPairInvite,
		"http://web:65536/#pin=" + testPairInvite,
		"https://web/#daemon=&pin=" + testPairInvite,
		"https://web/#daemon=wss:///ws&pin=" + testPairInvite,
	} {
		if _, _, ok := splitInvite(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestDaemonPairTypedLink(t *testing.T) {
	for _, tc := range []struct {
		name, start, link string
		valid             bool
	}{
		{"native", "", "wss://box/ws#pin=" + testPairInvite, true},
		{"short with suffix", "", "https://box/#pin=" + testPairInvite + "C", false},
		{"short in PIN field", "wss://old/ws", "https://box/#pin=" + testPairInvite, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, d := wideEnglishFixture(t)
			m.pairDaemon = fakePair(make(chan pairCall, 1), "123456", make(chan error))
			steppedPairing(m)
			m.openPairForm(tc.start, "")
			f := pairForm(t, m)
			typeText(t, m, tc.link)
			require.That(t, m.top().edit.Value() == tc.link, "rewrote the link while typing")
			if tc.start == "" {
				press(t, m, key(tea.KeyEnter)) // preview, not an attempt
			} else {
				press(t, m, key(tea.KeyTab))
			}
			if tc.valid {
				require.That(t, f.value(m.top(), pairFieldAddress) == "wss://box/ws" && f.pin == testPairInvite && !f.busy(), "link not ready for confirmation")
			} else {
				require.That(t, f.failed && !f.busy() && f.pin == "", "accepted a valid prefix of an invalid link")
			}
			noRequest(t, d)
		})
	}
}

// A pasted share link fills the address and PIN fields; the
// check code shows while the host decides; the approved credential is saved
// with the name, even in a client without a workspace switcher.
func TestDaemonPairApproved(t *testing.T) {
	m, d := wideEnglishFixture(t)
	cur, conn := m.cur, m.conn
	calls, result := make(chan pairCall, 1), make(chan error, 1)
	m.pairDaemon = fakePair(calls, "123456", result)
	steppedPairing(m)
	m.openDaemonMenu()
	press(t, m, key(tea.KeyUp), key(tea.KeyEnter))
	drain(t, m, m.update(tea.PasteMsg{Content: "wss://Box.example/ws#pin=" + testPairInvite}))
	f := pairForm(t, m)
	require.Thatf(t, f.value(m.top(), pairFieldAddress) == "wss://Box.example/ws" && f.pin == testPairInvite, "link not split: %q %q", f.value(m.top(), pairFieldAddress), f.pin)
	mustContain(t, m, testPairInvite)
	mustNotContain(t, m, "#pin=")
	press(t, m, key(tea.KeyTab), key(tea.KeyTab)) // to the name
	typeText(t, m, "构建机")
	press(t, m, key(tea.KeyTab))
	require.That(t, f.focus == pairFieldAddress, "unexpected field after the name")
	press(t, m, key(tea.KeyEnter))
	c := <-calls
	require.Thatf(t, c.address == "wss://Box.example/ws" && c.invite == testPairInvite && strings.HasPrefix(c.label, "mogu TUI"), "call %+v", c)
	require.Thatf(t, f.phase == pairConnecting && strings.Contains(screen(m), "Connecting"), "not connecting: %+v", f)
	nextPair(t, m, f) // pending
	require.That(t, f.phase == pairPending, "check code missing")
	mustContain(t, m, "Check code 123 456", "left")
	press(t, m, key('x')) // fields are locked
	drain(t, m, m.update(tea.PasteMsg{Content: "wss://other.example/ws#pin=" + testPairInvite2}))
	require.That(t, f.pin == testPairInvite, "PIN edited while pairing")
	require.That(t, f.value(m.top(), pairFieldAddress) == c.address && f.values[pairFieldName] == "构建机", "edited while pairing")
	result <- nil
	nextPair(t, m, f) // approved
	require.That(t, m.top() == nil && m.pairing == nil, "pairing reopened the menu")
	saved, _ := config.ReadPreferences().DaemonBookmarks()
	require.Thatf(t, len(saved) == 1 && saved[0] == "wss://box.example/ws", "saved %v", saved)
	tok, err := config.SavedDaemonToken("wss://box.example/ws")
	require.Thatf(t, err == nil && tok == testCredential, "credential not remembered: %v", err)
	aliases, _ := config.DaemonAliases()
	require.Thatf(t, aliases["wss://box.example/ws"] == "构建机" && m.daemonAliases["wss://box.example/ws"] == "构建机", "name %v", aliases)
	mustNotContain(t, m, testCredential)
	require.Thatf(t, !strings.Contains(m.toast.text, testCredential) && strings.Contains(m.toast.text, "not available"), "toast %q", m.toast.text)
	require.That(t, m.cur == cur && m.conn == conn && c.ctx.Err() != nil, "session changed or attempt context left open")
	noRequest(t, d)
}

// Re-pairing the startup address supersedes its dialer and reconnects even
// when the old chat connection is still healthy.
func TestDaemonPairCurrentAddress(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	url, conn, gen := m.daemonURL, m.conn, m.generation
	var targets []DaemonTarget
	switchConnect(m, map[string]proto.DaemonInfo{url: m.info}, nil, &targets)
	calls := make(chan pairCall, 1)
	m.pairDaemon = fakePair(calls, "654321", nil)
	m.openPairForm(url, "")
	typeText(t, m, testPairInvite)
	press(t, m, key(tea.KeyEnter))
	select {
	case c := <-calls:
		require.Thatf(t, c.invite == testPairInvite, "typed invite %q", c.invite)
	case <-time.After(2 * time.Second):
		t.Fatal("no pairing call")
	}
	require.That(t, m.top() == nil && m.startDial == nil && m.generation > gen && m.conn != nil && m.conn != conn)
	require.That(t, len(targets) == 1 && targets[0].URL == url && targets[0].Token == testCredential)
	tok, err := config.SavedDaemonToken(url)
	require.Thatf(t, err == nil && tok == testCredential, "replacement credential not saved: %v", err)
	expect(t, d, proto.MethodSessionsLive, nil)
}

// Esc cancels the attempt and keeps the form; a late credential is dropped.
// Closing the form or losing the connection cancels too.
func TestDaemonPairCancelDropsStaleResult(t *testing.T) {
	for _, how := range []string{"esc", "close", "disconnect"} {
		t.Run(how, func(t *testing.T) {
			m, d := wideEnglishFixture(t)
			calls, result := make(chan pairCall, 1), make(chan error, 1)
			m.pairDaemon = fakePair(calls, "111222", result)
			submitSteppedPairing(t, m)
			c := <-calls
			f := pairForm(t, m)
			nextPair(t, m, f)
			switch how {
			case "esc":
				press(t, m, key(tea.KeyEscape))
				require.Thatf(t, pairForm(t, m) == f && !f.busy() && strings.Contains(f.message, "cancelled"), "Esc %+v", f)
			case "close":
				m.dropModals(func(*popup) bool { return true })
				m.update(tea.WindowSizeMsg{Width: m.width, Height: m.height})
			case "disconnect":
				m.retry = 1
				m.update(wireMsg{gen: m.generation, closed: true})
			}
			require.That(t, c.ctx.Err() != nil && m.pairing == nil, "attempt not cancelled")
			result <- nil // the fake answers with a credential anyway
			select {
			case ev := <-f.events:
				m.update(ev)
			case <-time.After(2 * time.Second):
				t.Fatal("no final event")
			}
			saved, _ := config.ReadPreferences().DaemonBookmarks()
			require.Thatf(t, len(saved) == 0, "stale credential saved: %v", saved)
			if how == "esc" {
				noRequest(t, d)
			}
		})
	}
}

func submitSteppedPairing(t *testing.T, m *Model) {
	t.Helper()
	steppedPairing(m)
	m.openPairForm("wss://remote.example/ws", "")
	typeText(t, m, testPairInvite)
	press(t, m, key(tea.KeyEnter))
}

// Failures show fixed texts; a used PIN is cleared, an unreachable daemon
// keeps it for another try.
func TestDaemonPairErrors(t *testing.T) {
	for _, tc := range []struct {
		err     error
		want    string
		keepPIN bool
	}{
		{client.ErrPairRejected, "Not approved", false},
		{client.ErrPairTimeout, "timed out", false},
		{client.ErrPairUnreachable, "unreachable", true},
		{client.ErrPairProtocol, "protocol", true},
	} {
		m, d := wideEnglishFixture(t)
		calls, result := make(chan pairCall, 1), make(chan error, 1)
		m.pairDaemon = fakePair(calls, "", result)
		submitSteppedPairing(t, m)
		<-calls
		result <- tc.err
		f := pairForm(t, m)
		nextPair(t, m, f)
		require.Thatf(t, !f.busy() && f.failed && strings.Contains(f.message, tc.want) && (f.pin != "") == tc.keepPIN, "%v: %+v", tc.err, f)
		require.That(t, strings.Contains(screen(m), testPairInvite) == tc.keepPIN, "PIN display disagrees with failed attempt state")
		saved, _ := config.ReadPreferences().DaemonBookmarks()
		require.Thatf(t, len(saved) == 0, "saved after %v", tc.err)
		noRequest(t, d)
	}
	// A credential without a check code first is never accepted.
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	calls := make(chan pairCall, 1)
	m.pairDaemon = fakePair(calls, "", nil)
	submitSteppedPairing(t, m)
	<-calls
	f := pairForm(t, m)
	nextPair(t, m, f)
	saved, _ := config.ReadPreferences().DaemonBookmarks()
	require.That(t, len(saved) == 0 && f.failed, "credential accepted without a check code")
}

// Local checks: no network for remote ws://, the local daemon, an invalid
// PIN or a missing address. Pasting or typing extra or illegal characters
// must never be truncated or stripped into a valid PIN.
func TestDaemonPairRefusedLocally(t *testing.T) {
	m, d := wideEnglishFixture(t)
	called := false
	m.pairDaemon = func(context.Context, string, string, string, func(string)) (string, error) {
		called = true
		return "", errors.New("x")
	}
	m.opts.DaemonLocal, m.daemonURL = true, "ws://127.0.0.1:8765/ws"
	for _, tc := range []struct{ addr, pin, want string }{
		{"", testPairInvite, "Enter the daemon"},
		{"ws://8.8.8.8:7777/ws", testPairInvite, "wss://"},
		{"ws://box.lan:7777/ws", testPairInvite, "wss://"},
		{"ws://127.0.0.1:8765/ws", testPairInvite, "local daemon"},
		{"wss://remote.example/ws", "1234567", "43-character"},
		{"wss://remote.example/ws", testPairInvite[:42], "43-character"},
		{"wss://remote.example/ws", testPairInvite + "A", "43-character"},
		{"wss://remote.example/ws", testPairInvite + "=", "43-character"},
		{"wss://remote.example/ws", testPairInviteNonCanonical, "43-character"},
		{"wss://remote.example/ws", "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmn+/0", "43-character"},
	} {
		m.openPairForm(tc.addr, "")
		f := pairForm(t, m)
		f.pin = tc.pin
		press(t, m, key(tea.KeyEnter))
		require.Thatf(t, !called && !f.busy() && strings.Contains(f.message, tc.want), "%+v: %q", tc, f.message)
		press(t, m, key(tea.KeyEscape), key(tea.KeyEscape))
	}

	// Typing or pasting extra/illegal characters must stay intact and be refused.
	for _, tc := range []struct {
		name  string
		paste bool
		input string
	}{
		{"typed extra char", false, testPairInvite + "A"},
		{"typed illegal char", false, testPairInvite[:20] + "!" + testPairInvite[20:]},
		{"pasted extra char", true, testPairInvite + "A"},
		{"pasted padding", true, testPairInvite + "="},
		{"pasted illegal char", true, testPairInvite[:20] + "!" + testPairInvite[20:]},
		{"pasted internal newline", true, testPairInvite[:20] + "\n" + testPairInvite[20:]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m.openPairForm("wss://remote.example/ws", "")
			f := pairForm(t, m)
			if tc.paste {
				drain(t, m, m.update(tea.PasteMsg{Content: tc.input}))
			} else {
				typeText(t, m, tc.input)
			}
			press(t, m, key(tea.KeyEnter))
			require.Thatf(t, !called && !f.busy() && strings.Contains(f.message, "43-character"), "%s: pin=%q msg=%q", tc.name, f.pin, f.message)
			press(t, m, key(tea.KeyEscape), key(tea.KeyEscape))
		})
	}

	// Pasting a valid PIN with surrounding whitespace or starting with "http" works;
	// pasting an unrecognised link into the PIN field clears it rather than keeping it.
	m.openPairForm("wss://remote.example/ws", "")
	f := pairForm(t, m)
	drain(t, m, m.update(tea.PasteMsg{Content: "  " + testPairInvite + "\n"}))
	require.Thatf(t, f.pin == testPairInvite, "surrounding whitespace not trimmed: %q", f.pin)
	press(t, m, key('u', tea.ModCtrl))
	drain(t, m, m.update(tea.PasteMsg{Content: testPairInviteHTTP}))
	require.Thatf(t, f.pin == testPairInviteHTTP, "http-prefixed PIN mishandled: %q", f.pin)
	// Never leave the preceding valid invite usable after a failed paste.
	drain(t, m, m.update(tea.PasteMsg{Content: "wss://box/ws#pin=1234567"}))
	require.Thatf(t, f.pin == "" && f.failed && strings.Contains(f.message, "Unrecognised"), "bad link left in PIN: %q %q", f.pin, f.message)
	press(t, m, key(tea.KeyEscape), key(tea.KeyEscape))
	noRequest(t, d)
}

func TestDaemonPairFieldRenderingAndCursor(t *testing.T) {
	m, d := wideEnglishFixture(t)
	m.openPairForm("", "")
	f := pairForm(t, m)

	check := func(focused, col int, want [pairFields]string) {
		t.Helper()
		v := m.View()
		rows := strings.Split(v.Content, "\n")
		g := m.lay.popup
		x := m.lay.mainX + g.x
		top := ansi.Cut(ansi.Strip(rows[g.y]), x, x+1)
		require.Thatf(t, top == "┌", "expected square frame, got %q", top)
		for i, text := range want {
			y := g.y + f.rows[i]
			row := rows[y]
			before, rest, ok := strings.Cut(row, "\x1b[4m")
			field, _, ended := strings.Cut(rest, "\x1b[24m")
			require.Thatf(t, ok && ended && ansi.StringWidth(before) == x+4 && ansi.StringWidth(field) == g.w-8 && !strings.Contains(strings.TrimSuffix(field, "\x1b[m"), "\x1b[m") && !strings.Contains(strings.TrimSuffix(field, "\x1b[0m"), "\x1b[0m") && strings.TrimRight(ansi.Strip(field), " ") == text, "field %d: expected uninterrupted full-width underline on %q, got %q", i, text, row)
			color := m.opts.Theme.Muted
			if i == focused {
				color = m.opts.Theme.Text
			}
			require.Thatf(t, field == paint(fit(text, g.w-8), color) && ansi.Cut(ansi.Strip(rows[y-1]), x+2, x+4) == "  ", "field %d: unexpected focus style or indentation", i)
		}
		if focused >= 0 {
			require.Thatf(t, v.Cursor != nil && v.Cursor.X == x+4+col && v.Cursor.Y == g.y+f.rows[focused], "field %d: misplaced cursor %+v", focused, v.Cursor)
		} else {
			require.Thatf(t, v.Cursor == nil, "unexpected cursor %+v", v.Cursor)
		}
	}

	var want [pairFields]string
	check(pairFieldAddress, 0, want)
	m.top().edit.SetValue("wss://box/ws")
	want[pairFieldAddress] = "wss://box/ws"
	check(pairFieldAddress, len(want[pairFieldAddress]), want)
	press(t, m, key(tea.KeyTab))
	check(pairFieldPIN, 0, want)
	typeText(t, m, "A-_")
	drain(t, m, m.update(tea.PasteMsg{Content: "a!b"}))
	want[pairFieldPIN] = "A-_a!b"
	check(pairFieldPIN, 6, want)
	press(t, m, key(tea.KeyBackspace))
	want[pairFieldPIN] = "A-_a!"
	check(pairFieldPIN, 5, want)
	drain(t, m, m.update(tea.PasteMsg{Content: "wss://box/ws#pin=" + testPairInvite}))
	want[pairFieldPIN] = testPairInvite
	check(pairFieldPIN, len(testPairInvite), want)
	press(t, m, key(tea.KeyLeft))
	drain(t, m, m.update(tea.PasteMsg{Content: "wss://box/ws#pin=" + testPairInvite2}))
	want[pairFieldPIN] = testPairInvite2
	check(pairFieldPIN, len(testPairInvite2), want)
	press(t, m, key('u', tea.ModCtrl))
	want[pairFieldPIN] = ""
	check(pairFieldPIN, 0, want)
	g := m.lay.popup
	clickAt(t, m, m.lay.mainX+g.x+4, g.y+f.rows[pairFieldName]-1)
	check(pairFieldName, 0, want)
	m.top().edit.SetValue("构建机")
	want[pairFieldName] = "构建机"
	check(pairFieldName, 6, want)

	compact, g := m.renderPairForm(m.top(), f, 32, 3)
	require.Thatf(t, len(compact) == 3 && strings.HasPrefix(ansi.Strip(compact[0]), want[pairFieldName]) && g.editX == 0 && g.editW == 32 && g.cursor(m.top(), 3) != nil, "compact editor or cursor regressed: %q, %+v", compact, g)

	// Render a locked form without starting an actual pairing attempt.
	f.values[pairFieldName] = m.top().edit.Value()
	f.phase = pairConnecting
	m.top().hasEdit = false
	check(-1, 0, want)
	mustContain(t, m, "Connecting to the pairing endpoint", "Cancel pairing")
	noRequest(t, d)
}

// On a narrow Chinese pane, field and button hits use terminal cells.
func TestDaemonPairMouseNarrowChinese(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.Chinese)
	focusLive(t, m, d, "a")
	m.update(tea.WindowSizeMsg{Width: 60, Height: 30})
	called := false
	m.pairDaemon = func(context.Context, string, string, string, func(string)) (string, error) {
		called = true
		return "", nil
	}
	m.openPairForm("", "")
	f := pairForm(t, m)
	s := screen(m)
	for _, want := range []string{"添加 daemon", "地址或邀请链接", "PIN（43 字符）", "名称（可选）", "+ 添加  关闭"} {
		require.Thatf(t, strings.Contains(s, want), "missing %q:\n%s", want, s)
	}
	for _, row := range strings.Split(m.View().Content, "\n") {
		require.Thatf(t, ansi.StringWidth(row) <= 60, "row wider than the screen: %q", ansi.Strip(row))
	}
	// A 43-char PIN fits on a 60-col pane and still renders cleanly on a 40-col pane.
	f.setPIN(m.top(), testPairInvite)
	require.Thatf(t, strings.Contains(screen(m), testPairInvite), "43-char PIN missing on 60-col screen:\n%s", screen(m))
	m.update(tea.WindowSizeMsg{Width: 40, Height: 24})
	for _, row := range strings.Split(m.View().Content, "\n") {
		require.Thatf(t, ansi.StringWidth(row) <= 40, "row wider than 40-col screen: %q", ansi.Strip(row))
	}
	require.Thatf(t, f.rows[pairFieldPIN] > 0 && f.buttonRow > 0, "40-col pane collapsed pair form: rows=%v button=%d", f.rows, f.buttonRow)
	m.update(tea.WindowSizeMsg{Width: 60, Height: 30})
	f.setPIN(m.top(), "")
	s = screen(m)
	g := m.lay.popup
	at := func(col, row int) { clickAt(t, m, m.lay.mainX+g.x+col, g.y+row) }
	at(3, f.rows[pairFieldName])
	require.Thatf(t, f.focus == pairFieldName, "focus %d", f.focus)
	require.That(t, !strings.Contains(s, "记住设备凭据") && !strings.Contains(s, "勾选"))
	at(f.submitX0+1, f.buttonRow)
	require.Thatf(t, strings.Contains(f.message, "请填写 daemon 地址") && !called, "submit with no address: %q", f.message)
	g = m.lay.popup
	x := m.lay.mainX + g.x
	row := strings.Split(screen(m), "\n")[g.y+f.buttonRow]
	closeX := strings.LastIndex(row, "关闭")
	require.That(t, closeX >= 0, "missing close button")
	at(ansi.StringWidth(row[:closeX])-x+3, f.buttonRow) // second cell of the last CJK glyph
	require.That(t, m.findPopup(pairTag) == nil, "close button did not close")
	noRequest(t, d)
}

// A private IPv4 address may be paired over plain ws:// without any list;
// the form says to keep it on a trusted network.
func TestDaemonPairPrivateAddress(t *testing.T) {
	m, d := wideEnglishFixture(t)
	calls := make(chan pairCall, 2)
	steppedPairing(m)
	m.pairDaemon = fakePair(calls, "", make(chan error))
	m.openPairForm("ws://10.0.0.2:7777/ws", "")
	require.Thatf(t, strings.Contains(screen(m), "trusted network"), "no trusted-network hint:\n%s", screen(m))
	f := pairForm(t, m)
	f.pin = testPairInvite
	press(t, m, key(tea.KeyEnter))
	require.Thatf(t, f.busy(), "private address refused: %q", f.message)
	select {
	case c := <-calls:
		require.Thatf(t, c.address == "ws://10.0.0.2:7777/ws", "paired %q", c.address)
	case <-time.After(2 * time.Second):
		t.Fatal("no pairing call")
	}
	press(t, m, key(tea.KeyEscape))
	noRequest(t, d)
}

func TestSidebarClickAndProjectPickerHonorModalsAndBusyPairing(t *testing.T) {
	// 1. Busy pairing survives sidebar clicks and openProjectPickerAt.
	m, d := wideEnglishFixture(t)
	m.projectsKnown = true
	m.projects = []proto.Project{{Name: "project", Cwd: "/project"}}
	calls := make(chan pairCall, 2)
	steppedPairing(m)
	m.pairDaemon = fakePair(calls, "", make(chan error))
	m.openPairForm("ws://10.0.0.2:7777/ws", "")
	f := pairForm(t, m)
	f.pin = testPairInvite
	press(t, m, key(tea.KeyEnter))
	require.That(t, f.busy(), "pairing did not enter busy state")
	screen(m)
	_, _, layout := m.sidebarLayout(m.height)
	sideX, _ := m.sideContent()
	// Click New session row in the sidebar while pairing is busy.
	drain(t, m, m.update(tea.MouseClickMsg{X: sideX, Y: layout.NewRow, Button: tea.MouseLeft}))
	require.That(t, m.top() != nil && m.top().tag == pairTag && f.busy(), "sidebar click bypassed busy pairing")
	require.That(t, m.cur.session == "a", "sidebar click switched session under busy pairing")
	require.That(t, m.pointerShapeAt(sideX, layout.NewRow) == pointerText, "sidebar target advertised pointer under modal")
	// openProjectPickerAt must also refuse to discard busy pairing.
	require.That(t, m.openProjectPickerAt(true) == nil && m.picker == nil && m.top() != nil && m.top().tag == pairTag && f.busy(), "project picker bypassed busy pairing")
	press(t, m, key(tea.KeyEscape))
	require.That(t, !f.busy(), "Esc did not cancel busy pairing")
	press(t, m, key(tea.KeyEscape))
	require.That(t, m.findPopup(pairTag) == nil, "second Esc did not close pair form")
	m.modals = nil

	// 2. Sidebar click with a non-screen modal invokes p.cancel and does not trigger sidebarClick.
	cancelled := 0
	p := newPopup(kindConfirm, "Confirm")
	p.cancel = func(*Model) tea.Cmd {
		cancelled++
		return nil
	}
	m.push(p)
	screen(m)
	drain(t, m, m.update(tea.MouseClickMsg{X: sideX, Y: layout.NewRow, Button: tea.MouseLeft}))
	require.That(t, cancelled == 1 && m.top() == nil, "sidebar click bypassed modal p.cancel")
	require.That(t, m.cur.session == "a", "sidebar click navigated while dismissing modal")

	// 3. openProjectPickerAt dismisses modals through p.cancel instead of nil-ing m.modals.
	cancelled = 0
	p2 := newPopup(kindConfirm, "Dialog")
	p2.cancel = func(*Model) tea.Cmd {
		cancelled++
		return nil
	}
	m.push(p2)
	drain(t, m, m.openProjectPickerAt(true))
	require.That(t, cancelled == 1 && m.top() == nil && m.picker != nil, "openProjectPickerAt skipped p.cancel")
	expect(t, d, proto.MethodProjectsList, nil)
	noRequest(t, d)
}

func TestDaemonPairCustomKeybindingsTextPriority(t *testing.T) {
	const pin = "jkyqlsnhJKYQLSNH0123456789-_abcdefghijklmo0"
	require.That(t, proto.ValidPairInvite(pin), "test invite must be valid")

	for _, tc := range []struct {
		name, bindings, submitHint, cancelHint string
		up, down, submit, cancel               tea.KeyPressMsg
	}{
		{
			"printable bindings yield to text input",
			`{"tui.select.down":["j","shift+j"],"tui.select.up":"k","tui.select.confirm":"y",
			  "tui.input.submit":"s","tui.select.cancel":"q","tui.input.tab":"l",
			  "tui.input.newLine":"n","tui.editor.cursorLeft":"h"}`,
			"⏎ pair and connect", "esc close",
			key(tea.KeyUp), key(tea.KeyDown), key(tea.KeyEnter), key(tea.KeyEscape),
		},
		{
			"modifier shortcuts stay active",
			`{"tui.select.up":"ctrl+k","tui.select.down":"ctrl+j","tui.select.confirm":"ctrl+n","tui.select.cancel":"ctrl+x"}`,
			"^N pair and connect", "^X close",
			key('k', tea.ModCtrl), key('j', tea.ModCtrl), key('n', tea.ModCtrl), key('x', tea.ModCtrl),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, d := wideEnglishFixture(t)
			dir := t.TempDir()
			t.Setenv(proto.EnvStateDir, dir)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "tui.json"), []byte(`{"keybindings":`+tc.bindings+`}`), 0600))
			_, keys, err := config.ReadPreferences().Load()
			require.NoError(t, err)
			m.opts.Keys = keys
			calls := make(chan pairCall, 1)
			m.pairDaemon = fakePair(calls, "123456", nil)
			steppedPairing(m)
			m.openPairForm("", "")
			f := pairForm(t, m)
			mustContain(t, m, tc.submitHint, tc.cancelHint)

			const address = "wss://jkyqlsnh.example/ws"
			typeText(t, m, address)
			require.That(t, f.focus == pairFieldAddress && f.value(m.top(), pairFieldAddress) == address, "address intercepted")
			press(t, m, tc.down)
			require.That(t, f.focus == pairFieldPIN, "down did not focus PIN")
			press(t, m, tc.up)
			require.That(t, f.focus == pairFieldAddress, "up did not return to address")
			press(t, m, key(tea.KeyTab))
			require.That(t, f.focus == pairFieldPIN, "Tab did not focus PIN")

			for _, r := range pin {
				if r == 'J' {
					press(t, m, tea.KeyPressMsg{Code: 'j', Mod: tea.ModShift, Text: "J"})
				} else {
					press(t, m, key(r))
				}
			}
			require.That(t, pairForm(t, m) == f && !f.busy() && f.focus == pairFieldPIN && f.pin == pin, "PIN intercepted")
			press(t, m, key('u', tea.ModCtrl))
			require.That(t, f.pin == "", "Ctrl+U did not clear PIN")
			drain(t, m, m.update(tea.PasteMsg{Content: pin}))
			require.That(t, f.pin == pin, "paste did not fill PIN")

			press(t, m, key(tea.KeyTab))
			require.That(t, f.focus == pairFieldName, "Tab did not focus name")
			typeText(t, m, "jkyq box")
			require.That(t, f.value(m.top(), pairFieldName) == "jkyq box", "name intercepted")
			press(t, m, key(tea.KeyTab, tea.ModShift))
			require.That(t, f.focus == pairFieldPIN, "Shift+Tab did not move back to PIN")

			press(t, m, tc.submit)
			require.That(t, f.busy(), "submit did not start pairing")
			nextPair(t, m, f)
			c := <-calls
			require.That(t, c.address == address && c.invite == pin && f.phase == pairPending, "wrong pairing request")
			press(t, m, key('q'), key('j'), key('y'), key(tea.KeyEnter), key(tea.KeyTab))
			drain(t, m, m.update(tea.PasteMsg{Content: testPairInvite2}))
			require.That(t, f.phase == pairPending && f.pin == pin, "waiting state altered by locked input")
			press(t, m, tc.cancel)
			require.That(t, !f.busy() && m.findPopup(pairTag) != nil, "did not cancel busy pairing")
			press(t, m, tc.cancel)
			require.That(t, m.findPopup(pairTag) == nil, "second cancel did not close form")
			noRequest(t, d)
		})
	}
}
