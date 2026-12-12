package tui

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"

	tea "charm.land/bubbletea/v2"
)

const switchCredential = "mogu_dev_switchCredentialB000001"

// switchConnect is an Options.Connect over the fake daemons: it records the
// targets it was asked for and reports infos[URL] ("local" for Local).
func switchConnect(m *Model, infos map[string]proto.DaemonInfo, urls map[string]string, targets *[]DaemonTarget) {
	m.opts.Connect = func(dt DaemonTarget) Dialer {
		*targets = append(*targets, dt)
		return func(ctx context.Context) (*client.Client, proto.DaemonInfo, error) {
			address, token := dt.URL, dt.Token
			if dt.Local {
				address, token = urls["local"], "mogu_dev_localSwitchCredential01"
			}
			c, err := client.Dial(ctx, address, token)
			key := address
			if dt.Local {
				key = "local"
			}
			return c, infos[key], err
		}
	}
}

// chooseKey opens the daemon menu and chooses the entry with alias key k.
func chooseKey(t *testing.T, m *Model, k string) tea.Cmd {
	t.Helper()
	m.openDaemonMenu()
	st := daemonState(t, m)
	for i, it := range st.items {
		if it.key == k {
			return m.chooseDaemon(st, i+1)
		}
	}
	t.Fatalf("no menu entry %q in %+v", k, st.items)
	return nil
}

// flush discards the requests a fake daemon has seen so far.
func flush(d *fakeDaemon) {
	for {
		select {
		case <-d.requests:
		default:
			return
		}
	}
}

func tabIDs(m *Model) []int {
	var ids []int
	for _, t := range m.tabs {
		ids = append(ids, t.id)
	}
	return ids
}

// A → B → A: switching closes A's connection and dials B with its saved
// credential; B starts with one draft in its default directory and only B
// receives requests; A's late messages change nothing; back on A the tabs,
// order, focus and draft are restored and resubscribed. B's state is parked
// too: a second visit restores it instead of starting over.
func TestDaemonSwitchRoundTrip(t *testing.T) {
	m, dA := wideFixture(t)
	m.setLanguage(i18n.English)
	a := focusLive(t, m, dA, "a")
	focusLive(t, m, dA, "b")
	drain(t, m, m.activate(a))
	typeText(t, m, "draft A")
	order, keyA, genA, connA := tabIDs(m), m.daemonKey(), m.generation, m.conn
	rev := a.snapshot.Revision

	dB, urlB := newFakeDaemon(t)
	dB.on(proto.MethodSessionsLive, func(proto.Frame) (any, *proto.Error) { return proto.SessionsLive{}, nil })
	dB.on(proto.MethodProjectsList, func(proto.Frame) (any, *proto.Error) {
		return proto.ProjectsResult{Projects: []proto.Project{{Name: "bee", Cwd: "/b", LastUsed: 1}}}, nil
	})
	var targets []DaemonTarget
	switchConnect(m, map[string]proto.DaemonInfo{urlB: {PID: 9, StartedAt: 2, DefaultCwd: "/b", Hostname: "bee-host"}}, nil, &targets)
	if err := config.AddVerifiedDaemon(urlB, "Bee", switchCredential, true); err != nil {
		t.Fatal(err)
	}
	keyB := config.DaemonAliasKey(urlB, false)

	drain(t, m, chooseKey(t, m, keyB))
	if got, err := config.LastDaemon(); err != nil || got != keyB {
		t.Fatalf("successful switch not remembered: %q %v", got, err)
	}
	if m.daemonKey() != keyB || m.conn == nil || m.conn == connA || connA.Err() == nil {
		t.Fatalf("not switched: key %q conn %v old err %v", m.daemonKey(), m.conn, connA.Err())
	}
	if len(targets) != 1 || targets[0].URL != urlB || targets[0].Token != switchCredential || targets[0].Local {
		t.Fatalf("dialed %+v", targets)
	}
	if len(m.tabs) != 1 || m.cur.session != "" || m.opts.Cwd != "/b" || m.cur.cwd != "/b" || m.byHandle("a") != nil || m.info.PID != 9 {
		t.Fatalf("B scope: tabs %d cur %+v cwd %q", len(m.tabs), m.cur.session, m.opts.Cwd)
	}
	if !strings.Contains(m.toast.text, "Switched to Bee") || strings.Contains(m.toast.text, switchCredential) {
		t.Fatalf("toast %q", m.toast.text)
	}
	if s := screen(m); !strings.Contains(s, "Bee") || strings.Contains(s, switchCredential) {
		t.Fatalf("footer:\n%s", s)
	}
	expect(t, dB, proto.MethodSessionsLive, nil)
	noRequest(t, dA)

	// A's late wire message and failure are stale: no patch, no disconnect.
	m.update(wireMsg{gen: genA, Message: client.Message{Frame: proto.Frame{Event: proto.EventSessionPatch,
		Data: raw(proto.Patch{Session: "a", Revision: rev + 1, Meta: &proto.SessionMeta{}})}}})
	m.update(wireMsg{gen: genA, closed: true})
	m.update(localFailure{gen: genA, req: request{method: proto.MethodSessionPrompt}, err: errors.New("late")})
	if m.conn == nil || m.daemonKey() != keyB || a.snapshot.Revision != rev {
		t.Fatalf("stale message applied: conn %v key %q rev %d", m.conn, m.daemonKey(), a.snapshot.Revision)
	}
	// Requests now go to B only.
	flush(dB)
	drain(t, m, m.history())
	expect(t, dB, proto.MethodSessionsList, nil)
	noRequest(t, dA)
	flush(dB)
	m.cur.editor.SetValue("draft B")

	// Back to A, the startup daemon (not saved): restored and resubscribed.
	drain(t, m, chooseKey(t, m, keyA))
	if m.daemonKey() != keyA || m.conn == nil || m.cur != a || a.editor.Value() != "draft A" || !slices.Equal(tabIDs(m), order) {
		t.Fatalf("A not restored: key %q cur %v draft %q ids %v/%v", m.daemonKey(), m.cur == a, a.editor.Value(), tabIDs(m), order)
	}
	if len(targets) != 1 {
		t.Fatalf("the startup daemon was not dialed with its own dialer: %+v", targets)
	}
	var ref proto.SessionRef
	expect(t, dA, proto.MethodSessionSubscribe, &ref)
	if ref.Session != "a" {
		t.Fatalf("resubscribed %q", ref.Session)
	}
	if !strings.Contains(m.toast.text, "Switched to") || m.opts.Cwd != "/project" {
		t.Fatalf("toast %q cwd %q", m.toast.text, m.opts.Cwd)
	}
	noRequest(t, dB)

	// B again: its parked draft comes back.
	drain(t, m, chooseKey(t, m, keyB))
	if m.daemonKey() != keyB || len(m.tabs) != 1 || m.cur.editor.Value() != "draft B" || m.opts.Cwd != "/b" {
		t.Fatalf("B not restored: %q %q", m.cur.editor.Value(), m.opts.Cwd)
	}
}

// A switch whose daemon cannot be reached keeps retrying and says so once;
// the menu still switches back, and the old retry is ignored.
func TestDaemonSwitchFailureAndBack(t *testing.T) {
	m, dA := wideFixture(t)
	m.setLanguage(i18n.English)
	a := focusLive(t, m, dA, "a")
	keyA := m.daemonKey()
	const urlB = "ws://127.0.0.1:1/ws" // nothing listens there
	var targets []DaemonTarget
	switchConnect(m, nil, nil, &targets)
	if err := config.AddVerifiedDaemon(urlB, "", switchCredential, true); err != nil {
		t.Fatal(err)
	}
	keyB := config.DaemonAliasKey(urlB, false)
	if err := config.SaveLastDaemon(m.daemonURL, m.opts.DaemonLocal); err != nil {
		t.Fatal(err)
	}
	cmd := chooseKey(t, m, keyB)
	retry := m.update(cmd()) // the immediate dial fails
	if got, err := config.LastDaemon(); err != nil || got != keyA {
		t.Fatalf("failed switch replaced last daemon: %q %v", got, err)
	}
	if retry == nil || m.conn != nil || !m.link.switching || !strings.Contains(m.toast.text, "Cannot connect") {
		t.Fatalf("failure not reported: conn %v link %+v toast %q", m.conn, m.link, m.toast.text)
	}
	if s := screen(m); !strings.Contains(s, "Connecting to") {
		t.Fatalf("status:\n%s", s)
	}
	m.openDaemonMenu()
	if _, _, rows := daemonBox(t, m); !strings.Contains(strings.Join(rows, "\n"), "connecting") {
		t.Fatalf("card:\n%s", strings.Join(rows, "\n"))
	}
	m.closeDaemonMenu()

	drain(t, m, chooseKey(t, m, keyA))
	if m.conn == nil || m.daemonKey() != keyA || m.cur != a {
		t.Fatalf("not back on A: %v %q", m.conn, m.daemonKey())
	}
	expect(t, dA, proto.MethodSessionSubscribe, nil)
	conn := m.conn
	drain(t, m, retry) // the old retry fires late: dropped by generation
	if m.conn != conn || m.daemonKey() != keyA {
		t.Fatal("stale retry applied")
	}
}

// A credential paired without "remember" stays in memory only and is used
// to switch; a saved daemon without any credential opens the pairing form.
func TestDaemonSwitchMemoryCredential(t *testing.T) {
	m, dA := wideFixture(t)
	m.setLanguage(i18n.English)
	focusLive(t, m, dA, "a")
	dB, urlB := newFakeDaemon(t)
	var targets []DaemonTarget
	switchConnect(m, map[string]proto.DaemonInfo{urlB: {PID: 3, StartedAt: 3, DefaultCwd: "/project"}}, nil, &targets)
	calls := make(chan pairCall, 1)
	m.pairDaemon = fakePair(calls, "654321", nil)
	m.openPairForm(urlB, "")
	typeText(t, m, "7654321")
	press(t, m, key(tea.KeyEnter))
	<-calls
	if m.findPopup(pairTag) != nil || m.daemonKey() == config.DaemonAliasKey(urlB, false) {
		t.Fatal("pairing switched or did not finish")
	}
	if tok, err := config.SavedDaemonToken(urlB); err != nil || tok != "" {
		t.Fatalf("credential remembered: %v", err)
	}
	dir := os.Getenv(proto.EnvStateDir)
	filepath.WalkDir(dir, func(path string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), testCredential) {
				t.Errorf("credential written to %s", path)
			}
		}
		return nil
	})
	m.closeDaemonMenu()
	drain(t, m, chooseKey(t, m, config.DaemonAliasKey(urlB, false)))
	if len(targets) != 1 || targets[0].Token != testCredential || m.conn == nil {
		t.Fatalf("memory credential not used: %+v", targets)
	}
	expect(t, dB, proto.MethodSessionsLive, nil)
	if strings.Contains(screen(m), testCredential) || strings.Contains(m.toast.text, testCredential) {
		t.Fatal("credential shown")
	}

	// A saved address without a credential: the pairing form, no dial.
	if err := config.AddDaemonBookmark("wss://nocred.example/ws"); err != nil {
		t.Fatal(err)
	}
	m.openDaemonMenu()
	_, _, rows := daemonBox(t, m)
	if !strings.Contains(strings.Join(rows, "\n"), "needs pairing") {
		t.Fatalf("status:\n%s", strings.Join(rows, "\n"))
	}
	m.closeDaemonMenu()
	if cmd := chooseKey(t, m, config.DaemonAliasKey("wss://nocred.example/ws", false)); cmd != nil {
		t.Fatal("dialed without a credential")
	}
	if f := pairForm(t, m); f.values[pairFieldAddress] != "wss://nocred.example/ws" || len(targets) != 1 {
		t.Fatalf("form %+v targets %d", f, len(targets))
	}
}

// A refused credential stops the retries and asks to pair again; pairing
// the current daemon again reconnects it with the new credential.
func TestDaemonSwitchUnauthorized(t *testing.T) {
	m, dA := wideFixture(t)
	m.setLanguage(i18n.English)
	focusLive(t, m, dA, "a")
	dB, urlB := newGuardedDaemon(t, func(r *http.Request) bool {
		return r.Header.Get("Authorization") == "Bearer "+testCredential
	})
	var targets []DaemonTarget
	switchConnect(m, map[string]proto.DaemonInfo{urlB: {PID: 5, StartedAt: 5, DefaultCwd: "/project"}}, nil, &targets)
	if err := config.AddVerifiedDaemon(urlB, "", switchCredential, true); err != nil {
		t.Fatal(err)
	}
	keyB := config.DaemonAliasKey(urlB, false)
	cmd := chooseKey(t, m, keyB)
	if next := m.update(cmd()); next != nil {
		if msg := next(); msg != nil {
			if _, retry := msg.(retryMsg); retry {
				t.Fatal("retrying a refused credential")
			}
		}
	}
	if m.conn != nil || !m.link.authFailed || !strings.Contains(m.toast.text, "pair again") || strings.Contains(m.toast.text, switchCredential) {
		t.Fatalf("link %+v toast %q", m.link, m.toast.text)
	}
	if s := screen(m); !strings.Contains(s, "pairing was refused") {
		t.Fatalf("status:\n%s", s)
	}
	// The current card offers pairing again.
	m.openDaemonMenu()
	st := daemonState(t, m)
	m.chooseDaemon(st, 0)
	f := pairForm(t, m)
	if f.values[pairFieldAddress] != urlB {
		t.Fatalf("form %+v", f)
	}
	calls := make(chan pairCall, 1)
	m.pairDaemon = fakePair(calls, "654321", nil)
	typeText(t, m, "7654321")
	press(t, m, key(tea.KeyEnter))
	<-calls
	if m.conn == nil || m.daemonKey() != keyB || m.link.authFailed {
		t.Fatalf("not reconnected: %v %+v", m.conn, m.link)
	}
	expect(t, dB, proto.MethodSessionsLive, nil)
}

// This machine's daemon is offered when the client started elsewhere and a
// local daemon is running; a fresh visit uses the client's directory.
func TestDaemonSwitchLocal(t *testing.T) {
	m, dA := wideFixture(t)
	m.setLanguage(i18n.English)
	focusLive(t, m, dA, "a")
	m.opts.LocalAvailable = func() bool { return false }
	m.openDaemonMenu()
	if st := daemonState(t, m); len(st.items) != 0 {
		t.Fatalf("local offered without a daemon: %+v", st.items)
	}
	m.closeDaemonMenu()
	dL, urlL := newFakeDaemon(t)
	m.opts.LocalAvailable = func() bool { return true }
	m.opts.WorkDir = "/home/u/work"
	var targets []DaemonTarget
	switchConnect(m, map[string]proto.DaemonInfo{"local": {PID: 11, StartedAt: 11, DefaultCwd: "/elsewhere"}}, map[string]string{"local": urlL}, &targets)
	m.openDaemonMenu()
	_, st, rows := daemonBox(t, m)
	if len(st.items) != 1 || !st.items[0].local || !strings.Contains(strings.Join(rows, "\n"), "This machine") {
		t.Fatalf("menu %+v\n%s", st.items, strings.Join(rows, "\n"))
	}
	m.closeDaemonMenu()
	drain(t, m, chooseKey(t, m, config.LocalDaemonAliasKey))
	if len(targets) != 1 || !targets[0].Local || targets[0].Token != "" || m.daemonKey() != config.LocalDaemonAliasKey || m.launchCwd != "/home/u/work" {
		t.Fatalf("targets %+v key %q launch %q", targets, m.daemonKey(), m.launchCwd)
	}
	if got, err := config.LastDaemon(); err != nil || got != config.LocalDaemonAliasKey {
		t.Fatalf("local discovery not remembered: %q %v", got, err)
	}
	expect(t, dL, proto.MethodSessionsLive, nil)
	noRequest(t, dA)
}
