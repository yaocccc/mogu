package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

const testCredential = "mogu_dev_AAAAAAAAAAAAAAAAAAAAAAAA"

// pairForm is the open pairing form.
func pairForm(t *testing.T, m *Model) *daemonPairForm {
	t.Helper()
	p := m.top()
	if p == nil || p.tag != pairTag {
		t.Fatalf("no pairing form: %+v", p)
	}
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

// A pasted share link fills address and PIN without showing the PIN; the
// check code shows while the host decides; the approved credential is saved
// with the name, remembered only when asked, and the session is unchanged.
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
	if s := screen(m); strings.Contains(s, "1427462") || !strings.Contains(s, "7/7") || !strings.Contains(s, "•••••••") {
		t.Fatalf("PIN shown or not counted:\n%s", s)
	}
	press(t, m, key(tea.KeyTab), key(tea.KeyTab)) // to the name
	typeText(t, m, "构建机")
	press(t, m, key(tea.KeyTab), key(' ')) // remember
	if !f.remember {
		t.Fatal("Space did not toggle remember")
	}
	press(t, m, key(tea.KeyEnter))
	c := <-calls
	if c.address != "wss://Box.example/ws" || c.invite != "1427462" || !strings.HasPrefix(c.label, "mogu TUI") {
		t.Fatalf("call %+v", c)
	}
	if f.phase != pairConnecting || !strings.Contains(screen(m), "Connecting") {
		t.Fatalf("not connecting: %+v", f)
	}
	nextPair(t, m, f) // pending
	if s := screen(m); f.phase != pairPending || !strings.Contains(s, "Check code 123 456") || !strings.Contains(s, "left") {
		t.Fatalf("check code missing:\n%s", s)
	}
	press(t, m, key('x')) // fields are locked
	if f.value(m.top(), pairFieldRemember) != "" || f.values[pairFieldName] != "构建机" {
		t.Fatal("edited while pairing")
	}
	result <- nil
	nextPair(t, m, f) // approved
	if p := m.top(); p == nil || p.tag != "daemon" || m.pairing != nil {
		t.Fatalf("menu not reopened: %+v", p)
	}
	st := daemonState(t, m)
	if saved, _ := config.DaemonBookmarks(); len(saved) != 1 || saved[0] != "wss://box.example/ws" || st.selected != 1 {
		t.Fatalf("saved %v selected %d", saved, st.selected)
	}
	if tok, err := config.SavedDaemonToken("wss://box.example/ws"); err != nil || tok != testCredential {
		t.Fatalf("credential not remembered: %v", err)
	}
	if aliases, _ := config.DaemonAliases(); aliases["wss://box.example/ws"] != "构建机" {
		t.Fatalf("name %v", aliases)
	}
	if s := screen(m); strings.Contains(s, testCredential) || strings.Contains(m.toast.text, testCredential) || !strings.Contains(m.toast.text, "unchanged") {
		t.Fatalf("toast %q", m.toast.text)
	}
	if m.cur != cur || m.conn != conn || c.ctx.Err() == nil {
		t.Fatal("session changed or attempt context left open")
	}
	noRequest(t, d)
}

// The real event reader drives the whole exchange; without "remember" no
// credential is stored.
func TestDaemonPairDefaultReaderNotRemembered(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	focusLive(t, m, d, "a")
	calls := make(chan pairCall, 1)
	m.pairDaemon = fakePair(calls, "654321", nil)
	m.openPairForm("wss://remote.example/ws", "")
	typeText(t, m, "7654321")
	press(t, m, key(tea.KeyEnter))
	<-calls
	if m.findPopup(pairTag) != nil {
		t.Fatal("form still open")
	}
	if saved, _ := config.DaemonBookmarks(); len(saved) != 1 || saved[0] != "wss://remote.example/ws" {
		t.Fatalf("saved %v", saved)
	}
	if tok, err := config.SavedDaemonToken("wss://remote.example/ws"); err != nil || tok != "" {
		t.Fatalf("credential stored without remember: %v", err)
	}
	if !strings.Contains(m.toast.text, "not remembered") {
		t.Fatalf("toast %q", m.toast.text)
	}
	noRequest(t, d)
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
			steppedPairing(m)
			m.openPairForm("wss://remote.example/ws", "")
			typeText(t, m, "1234567")
			press(t, m, key(tea.KeyEnter))
			c := <-calls
			f := pairForm(t, m)
			nextPair(t, m, f)
			switch how {
			case "esc":
				press(t, m, key(tea.KeyEscape))
				if pairForm(t, m) != f || f.busy() || !strings.Contains(f.message, "cancelled") {
					t.Fatalf("Esc %+v", f)
				}
			case "close":
				m.dropModals(func(*popup) bool { return true })
				m.update(tea.WindowSizeMsg{Width: m.width, Height: m.height})
			case "disconnect":
				m.retry = 1
				m.update(wireMsg{gen: m.generation, closed: true})
			}
			if c.ctx.Err() == nil || m.pairing != nil {
				t.Fatal("attempt not cancelled")
			}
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
		steppedPairing(m)
		m.openPairForm("wss://remote.example/ws", "")
		typeText(t, m, "1234567")
		press(t, m, key(tea.KeyEnter))
		<-calls
		result <- tc.err
		f := pairForm(t, m)
		nextPair(t, m, f)
		if f.busy() || !f.failed || !strings.Contains(f.message, tc.want) || (f.pin != "") != tc.keepPIN {
			t.Fatalf("%v: %+v", tc.err, f)
		}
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
	steppedPairing(m)
	m.openPairForm("wss://remote.example/ws", "")
	typeText(t, m, "1234567")
	press(t, m, key(tea.KeyEnter))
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
		{"ws://10.0.0.2:7777/ws", "1234567", "wss://"},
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

// Chinese on a narrow pane: the mouse focuses fields and toggles remember,
// the buttons act and every row fits.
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
	for _, want := range []string{"添加 daemon", "地址或邀请链接", "PIN（7 位，不显示）", "名称（可选）", "在本机记住设备凭据", "[ 配对 ]"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q:\n%s", want, s)
		}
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
	at(3, f.rows[pairFieldRemember])
	if !f.remember || f.focus != pairFieldRemember {
		t.Fatal("click did not toggle remember")
	}
	at(f.submitX0+1, f.buttonRow)
	if !strings.Contains(f.message, "请填写 daemon 地址") || called {
		t.Fatalf("submit with no address: %q", f.message)
	}
	at(f.closeX0+1, f.buttonRow)
	if m.findPopup(pairTag) != nil {
		t.Fatal("cancel button did not close")
	}
	noRequest(t, d)
}

// An origin listed in the client's private-ws-origins.json may be paired
// over plain ws://.
func TestDaemonPairPrivateOrigin(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	focusLive(t, m, d, "a")
	dir, err := endpoint.StateDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, client.PrivateOriginsFile), []byte(`["ws://10.0.0.2:7777"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	calls := make(chan pairCall, 2)
	steppedPairing(m)
	m.pairDaemon = fakePair(calls, "", make(chan error))
	m.openPairForm("ws://10.0.0.2:7778/ws", "")
	f := pairForm(t, m)
	f.pin = "1234567"
	press(t, m, key(tea.KeyEnter))
	if f.busy() || len(calls) != 0 || !strings.Contains(f.message, client.PrivateOriginsFile) {
		t.Fatalf("unlisted port: %q", f.message)
	}
	press(t, m, key(tea.KeyEscape), key(tea.KeyEscape))
	m.openPairForm("ws://10.0.0.2:7777/ws", "")
	f = pairForm(t, m)
	f.pin = "1234567"
	press(t, m, key(tea.KeyEnter))
	if !f.busy() {
		t.Fatalf("listed origin refused: %q", f.message)
	}
	select {
	case c := <-calls:
		if c.address != "ws://10.0.0.2:7777/ws" {
			t.Fatalf("paired %q", c.address)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no pairing call")
	}
	press(t, m, key(tea.KeyEscape))
}
