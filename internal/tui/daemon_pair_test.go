package tui

import (
	"context"
	"errors"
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

const testCredential = "mogu_dev_AAAAAAAAAAAAAAAAAAAAAAAA"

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
		{"  wss://box.example/ws#pin=0012345 ", "wss://box.example/ws", "0012345"},
		{"ws://127.0.0.1:8765/ws?pin=1427462", "ws://127.0.0.1:8765/ws", "1427462"},
		{"https://web.example/app/#daemon=wss%3A%2F%2Fbox.example%2Fws&pin=7654321", "wss://box.example/ws", "7654321"},
	} {
		addr, pin, ok := splitInvite(tc.in)
		if !ok || addr != tc.addr || pin != tc.pin {
			t.Errorf("%q: %q %q %v", tc.in, addr, pin, ok)
		}
	}
	for _, bad := range []string{
		"wss://box/ws?token=x", "wss://box/ws#pin=123", "wss://box/ws?pin=1234567#pin=1234567",
		"wss://u:p@box/ws#pin=1234567", "https://web/?daemon=wss://box/ws&pin=1234567",
		"https://web/#daemon=http%3A%2F%2Fbox&pin=1234567", "https://web/#daemon=wss%3A%2F%2Fbox%3Fx%3D1&pin=1234567",
		"https://web/#pin=1234567", "wss://box/ws?pin=1234567&x=1",
	} {
		if _, _, ok := splitInvite(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}

// A pasted share link fills the address and PIN fields; the
// check code shows while the host decides; the approved credential is saved
// with the name, even in a client without a workspace switcher.
func TestDaemonPairApproved(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	focusLive(t, m, d, "a")
	cur, conn := m.cur, m.conn
	calls, result := make(chan pairCall, 1), make(chan error, 1)
	m.pairDaemon = fakePair(calls, "123456", result)
	steppedPairing(m)
	m.openDaemonMenu()
	press(t, m, key(tea.KeyUp), key(tea.KeyEnter))
	drain(t, m, m.update(tea.PasteMsg{Content: "wss://Box.example/ws#pin=1427462"}))
	f := pairForm(t, m)
	if f.value(m.top(), pairFieldAddress) != "wss://Box.example/ws" || f.pin != "1427462" {
		t.Fatalf("link not split: %q %q", f.value(m.top(), pairFieldAddress), f.pin)
	}
	if s := screen(m); !strings.Contains(s, "1427462") || strings.Contains(s, "#pin=") {
		t.Fatalf("invite was not split into visible fields:\n%s", s)
	}
	press(t, m, key(tea.KeyTab), key(tea.KeyTab)) // to the name
	typeText(t, m, "构建机")
	press(t, m, key(tea.KeyTab))
	require.That(t, f.focus == pairFieldAddress, "unexpected field after the name")
	press(t, m, key(tea.KeyEnter))
	c := <-calls
	require.Thatf(t, c.address == "wss://Box.example/ws" && c.invite == "1427462" && strings.HasPrefix(c.label, "mogu TUI"), "call %+v", c)
	require.Thatf(t, f.phase == pairConnecting && strings.Contains(screen(m), "Connecting"), "not connecting: %+v", f)
	nextPair(t, m, f) // pending
	if s := screen(m); f.phase != pairPending || !strings.Contains(s, "Check code 123 456") || !strings.Contains(s, "left") {
		t.Fatalf("check code missing:\n%s", s)
	}
	press(t, m, key('x')) // fields are locked
	drain(t, m, m.update(tea.PasteMsg{Content: "wss://other.example/ws#pin=7654321"}))
	require.That(t, f.pin == "1427462", "PIN edited while pairing")
	require.That(t, f.value(m.top(), pairFieldAddress) == c.address && f.values[pairFieldName] == "构建机", "edited while pairing")
	result <- nil
	nextPair(t, m, f) // approved
	require.That(t, m.top() == nil && m.pairing == nil, "pairing reopened the menu")
	if saved, _ := config.DaemonBookmarks(); len(saved) != 1 || saved[0] != "wss://box.example/ws" {
		t.Fatalf("saved %v", saved)
	}
	if tok, err := config.SavedDaemonToken("wss://box.example/ws"); err != nil || tok != testCredential {
		t.Fatalf("credential not remembered: %v", err)
	}
	if aliases, _ := config.DaemonAliases(); aliases["wss://box.example/ws"] != "构建机" || m.daemonAliases["wss://box.example/ws"] != "构建机" {
		t.Fatalf("name %v", aliases)
	}
	if s := screen(m); strings.Contains(s, testCredential) || strings.Contains(m.toast.text, testCredential) || !strings.Contains(m.toast.text, "not available") {
		t.Fatalf("toast %q", m.toast.text)
	}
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
	m.pairDaemon = fakePair(make(chan pairCall, 1), "654321", nil)
	m.openPairForm(url, "")
	typeText(t, m, "7654321")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top() == nil && m.startDial == nil && m.generation > gen && m.conn != nil && m.conn != conn)
	require.That(t, len(targets) == 1 && targets[0].URL == url && targets[0].Token == testCredential)
	if tok, err := config.SavedDaemonToken(url); err != nil || tok != testCredential {
		t.Fatalf("replacement credential not saved: %v", err)
	}
	expect(t, d, proto.MethodSessionsLive, nil)
}

// Esc cancels the attempt and keeps the form; a late credential is dropped.
// Closing the form or losing the connection cancels too.
func TestDaemonPairCancelDropsStaleResult(t *testing.T) {
	for _, how := range []string{"esc", "close", "disconnect"} {
		t.Run(how, func(t *testing.T) {
			m, d := wideFixture(t)
			m.setLanguage(i18n.English)
			focusLive(t, m, d, "a")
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
			if saved, _ := config.DaemonBookmarks(); len(saved) != 0 {
				t.Fatalf("stale credential saved: %v", saved)
			}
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
	typeText(t, m, "1234567")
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
		m, d := wideFixture(t)
		m.setLanguage(i18n.English)
		focusLive(t, m, d, "a")
		calls, result := make(chan pairCall, 1), make(chan error, 1)
		m.pairDaemon = fakePair(calls, "", result)
		submitSteppedPairing(t, m)
		<-calls
		result <- tc.err
		f := pairForm(t, m)
		nextPair(t, m, f)
		require.Thatf(t, !f.busy() && f.failed && strings.Contains(f.message, tc.want) && (f.pin != "") == tc.keepPIN, "%v: %+v", tc.err, f)
		require.That(t, strings.Contains(screen(m), "1234567") == tc.keepPIN, "PIN display disagrees with failed attempt state")
		if saved, _ := config.DaemonBookmarks(); len(saved) != 0 {
			t.Fatalf("saved after %v", tc.err)
		}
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
	if saved, _ := config.DaemonBookmarks(); len(saved) != 0 || !f.failed {
		t.Fatal("credential accepted without a check code")
	}
}

// Local checks: no network for remote ws://, the local daemon, a short
// PIN or a missing address.
func TestDaemonPairRefusedLocally(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	focusLive(t, m, d, "a")
	called := false
	m.pairDaemon = func(context.Context, string, string, string, func(string)) (string, error) {
		called = true
		return "", errors.New("x")
	}
	m.opts.DaemonLocal, m.daemonURL = true, "ws://127.0.0.1:8765/ws"
	for _, tc := range []struct{ addr, pin, want string }{
		{"", "1234567", "Enter the daemon"},
		{"ws://8.8.8.8:7777/ws", "1234567", "wss://"},
		{"ws://box.lan:7777/ws", "1234567", "wss://"},
		{"ws://127.0.0.1:8765/ws", "1234567", "local daemon"},
		{"wss://remote.example/ws", "123", "7-digit"},
	} {
		m.openPairForm(tc.addr, "")
		f := pairForm(t, m)
		f.pin = tc.pin
		press(t, m, key(tea.KeyEnter))
		if called || f.busy() || !strings.Contains(f.message, tc.want) {
			t.Fatalf("%+v: %q", tc, f.message)
		}
		press(t, m, key(tea.KeyEscape), key(tea.KeyEscape))
	}
	noRequest(t, d)
}

func TestDaemonPairFieldRenderingAndCursor(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	focusLive(t, m, d, "a")
	m.openPairForm("", "")
	f := pairForm(t, m)

	check := func(focused, col int, want [pairFields]string) {
		t.Helper()
		v := m.View()
		rows := strings.Split(v.Content, "\n")
		g := m.lay.popup
		x := m.lay.mainX + g.x
		if top := ansi.Cut(ansi.Strip(rows[g.y]), x, x+1); top != "┌" {
			t.Fatalf("expected square frame, got %q", top)
		}
		for i, text := range want {
			y := g.y + f.rows[i]
			row := rows[y]
			before, rest, ok := strings.Cut(row, "\x1b[4m")
			field, _, ended := strings.Cut(rest, "\x1b[24m")
			if !ok || !ended || ansi.StringWidth(before) != x+4 || ansi.StringWidth(field) != g.w-8 ||
				strings.Contains(strings.TrimSuffix(field, "\x1b[m"), "\x1b[m") ||
				strings.Contains(strings.TrimSuffix(field, "\x1b[0m"), "\x1b[0m") ||
				strings.TrimRight(ansi.Strip(field), " ") != text {
				t.Fatalf("field %d: expected uninterrupted full-width underline on %q, got %q", i, text, row)
			}
			color := m.opts.Theme.Muted
			if i == focused {
				color = m.opts.Theme.Text
			}
			if field != paint(fit(text, g.w-8), color) ||
				ansi.Cut(ansi.Strip(rows[y-1]), x+2, x+4) != "  " {
				t.Fatalf("field %d: unexpected focus style or indentation", i)
			}
		}
		if focused >= 0 {
			if v.Cursor == nil || v.Cursor.X != x+4+col || v.Cursor.Y != g.y+f.rows[focused] {
				t.Fatalf("field %d: misplaced cursor %+v", focused, v.Cursor)
			}
		} else if v.Cursor != nil {
			t.Fatalf("unexpected cursor %+v", v.Cursor)
		}
	}

	var want [pairFields]string
	check(pairFieldAddress, 0, want)
	m.top().edit.SetValue("wss://box/ws")
	want[pairFieldAddress] = "wss://box/ws"
	check(pairFieldAddress, len(want[pairFieldAddress]), want)
	press(t, m, key(tea.KeyTab))
	check(pairFieldPIN, 0, want)
	typeText(t, m, "52")
	drain(t, m, m.update(tea.PasteMsg{Content: "a91846z999"}))
	want[pairFieldPIN] = "5291846"
	check(pairFieldPIN, 7, want)
	press(t, m, key(tea.KeyBackspace))
	want[pairFieldPIN] = "529184"
	check(pairFieldPIN, 6, want)
	drain(t, m, m.update(tea.PasteMsg{Content: "wss://box/ws#pin=7654321"}))
	want[pairFieldPIN] = "7654321"
	check(pairFieldPIN, 7, want)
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
	if len(compact) != 3 || !strings.HasPrefix(ansi.Strip(compact[0]), want[pairFieldName]) || g.editX != 0 ||
		g.editW != 32 || g.cursor(m.top(), 3) == nil {
		t.Fatalf("compact editor or cursor regressed: %q, %+v", compact, g)
	}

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
	for _, want := range []string{"添加 daemon", "地址或邀请链接", "PIN（7 位）", "名称（可选）", "+ 添加  关闭"} {
		require.Thatf(t, strings.Contains(s, want), "missing %q:\n%s", want, s)
	}
	for _, row := range strings.Split(m.View().Content, "\n") {
		if ansi.StringWidth(row) > 60 {
			t.Fatalf("row wider than the screen: %q", ansi.Strip(row))
		}
	}
	g := m.lay.popup
	at := func(col, row int) { clickAt(t, m, m.lay.mainX+g.x+col, g.y+row) }
	at(3, f.rows[pairFieldName])
	if f.focus != pairFieldName {
		t.Fatalf("focus %d", f.focus)
	}
	require.That(t, !strings.Contains(s, "记住设备凭据") && !strings.Contains(s, "勾选"))
	at(f.submitX0+1, f.buttonRow)
	if !strings.Contains(f.message, "请填写 daemon 地址") || called {
		t.Fatalf("submit with no address: %q", f.message)
	}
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
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	focusLive(t, m, d, "a")
	calls := make(chan pairCall, 2)
	steppedPairing(m)
	m.pairDaemon = fakePair(calls, "", make(chan error))
	m.openPairForm("ws://10.0.0.2:7777/ws", "")
	if !strings.Contains(screen(m), "trusted network") {
		t.Fatalf("no trusted-network hint:\n%s", screen(m))
	}
	f := pairForm(t, m)
	f.pin = "1234567"
	press(t, m, key(tea.KeyEnter))
	if !f.busy() {
		t.Fatalf("private address refused: %q", f.message)
	}
	select {
	case c := <-calls:
		require.Thatf(t, c.address == "ws://10.0.0.2:7777/ws", "paired %q", c.address)
	case <-time.After(2 * time.Second):
		t.Fatal("no pairing call")
	}
	press(t, m, key(tea.KeyEscape))
	noRequest(t, d)
}
