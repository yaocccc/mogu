package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yaocccc/mogu/internal/proto"
)

const pairMaster = "master-secret"

type pairFixture struct {
	s             *Server
	public, local string // http base URLs
}

// pairHome points HOME at a fresh temporary directory, so the legacy
// ~/.config/mogud location is never looked up in the real home.
func pairHome(t *testing.T) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	return home
}

// newPairFixture starts a daemon. With a state directory the caller must
// have isolated HOME (pairHome) so restarts share the paired devices.
func newPairFixture(t *testing.T, stateDir string) *pairFixture {
	t.Helper()
	root := t.TempDir()
	if stateDir == "" {
		pairHome(t)
	} else if home, _ := os.UserHomeDir(); !strings.HasPrefix(home, os.TempDir()) {
		t.Fatal("isolate HOME before using a state directory")
	}
	agent := filepath.Join(root, "agent")
	if err := os.MkdirAll(agent, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Token: pairMaster, AgentDir: agent, Cwd: root, NoPlanUsage: true, StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	pub := httptest.NewServer(s)
	// The local handler is served on a Unix socket in production; tests reach
	// it over loopback TCP only to drive the host controls.
	loc := httptest.NewServer(s.LocalHandler())
	t.Cleanup(func() { pub.Close(); loc.Close(); _ = s.Close() })
	return &pairFixture{s: s, public: pub.URL, local: loc.URL}
}

func wsURL(base, path string) string { return "ws" + strings.TrimPrefix(base, "http") + path }

func (f *pairFixture) control(t *testing.T, method, path string, body any, out any) int {
	t.Helper()
	var rd *strings.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	} else {
		rd = strings.NewReader("")
	}
	req, _ := http.NewRequest(method, f.local+path, rd)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil && resp.StatusCode == 200 {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
	}
	return resp.StatusCode
}

func (f *pairFixture) open(t *testing.T) proto.PairingOpened {
	t.Helper()
	var o proto.PairingOpened
	if code := f.control(t, "POST", proto.PairingOpenPath, nil, &o); code != 200 || o.Invite == "" {
		t.Fatalf("open %d %+v", code, o)
	}
	return o
}

func readReply(t *testing.T, c *websocket.Conn) (proto.PairReply, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, data, err := c.Read(ctx)
	if err != nil {
		return proto.PairReply{}, err
	}
	var r proto.PairReply
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	return r, nil
}

// startPair connects to /pair and sends the first frame.
func (f *pairFixture) startPair(t *testing.T, invite, label string) *websocket.Conn {
	t.Helper()
	c, _, err := websocket.Dial(t.Context(), wsURL(f.public, proto.PairPath), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	data, _ := json.Marshal(proto.PairRequest{Invite: invite, Label: label})
	if err := c.Write(t.Context(), websocket.MessageText, data); err != nil {
		t.Fatal(err)
	}
	return c
}

// pair runs the whole flow and returns the credential and device ID.
func (f *pairFixture) pair(t *testing.T, label string) (string, string) {
	t.Helper()
	c := f.startPair(t, f.open(t).Invite, label)
	pending, err := readReply(t, c)
	if err != nil || pending.State != proto.PairPending {
		t.Fatalf("pending %+v %v", pending, err)
	}
	var dev proto.PairedDevice
	if code := f.control(t, "POST", proto.PairingApprovePath, proto.PairingApprove{Check: pending.Check}, &dev); code != 200 {
		t.Fatalf("approve %d", code)
	}
	ok, err := readReply(t, c)
	if err != nil || ok.State != proto.PairApproved || ok.DeviceID != dev.ID {
		t.Fatalf("approved %+v %v", ok, err)
	}
	return ok.Credential, ok.DeviceID
}

func dialStatus(t *testing.T, url string, opts *websocket.DialOptions) int {
	t.Helper()
	c, resp, err := websocket.Dial(t.Context(), url, opts)
	if err == nil {
		c.CloseNow()
		return 101
	}
	if resp == nil {
		t.Fatalf("dial %s: %v", url, err)
	}
	return resp.StatusCode
}

func daemonInfo(t *testing.T, c *websocket.Conn) proto.DaemonInfo {
	t.Helper()
	if err := c.Write(t.Context(), websocket.MessageText, []byte(`{"id":1,"method":"`+proto.MethodDaemonInfo+`"}`)); err != nil {
		t.Fatal(err)
	}
	for {
		_, data, err := c.Read(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var fr proto.Frame
		_ = json.Unmarshal(data, &fr)
		if fr.ID == 1 {
			var info proto.DaemonInfo
			if fr.Error != nil || json.Unmarshal(fr.Result, &info) != nil {
				t.Fatalf("daemon.info %s", data)
			}
			return info
		}
	}
}

// The public listener never accepts the master token, query credentials or
// forged headers, and has no host controls; the local handler refuses
// browsers and device credentials.
func TestPublicListenerAuthBoundary(t *testing.T) {
	f := newPairFixture(t, "")
	ws := wsURL(f.public, proto.WSPath)
	for name, opts := range map[string]*websocket.DialOptions{
		"none":        nil,
		"master":      {HTTPHeader: http.Header{"Authorization": {"Bearer " + pairMaster}}},
		"subprotocol": {Subprotocols: []string{proto.WSSubprotocol, proto.WSAuthSubprotocolPrefix + pairMaster}},
		"forged":      {HTTPHeader: http.Header{"Authorization": {"Bearer " + pairMaster}, "X-Forwarded-For": {"127.0.0.1"}, "Origin": {"http://127.0.0.1"}, "Host": {"localhost"}}},
	} {
		if code := dialStatus(t, ws, opts); code != 401 {
			t.Fatalf("%s: status %d", name, code)
		}
	}
	if code := dialStatus(t, ws+"?token="+pairMaster, nil); code != 401 {
		t.Fatalf("query token: %d", code)
	}
	for _, p := range []string{proto.PairingOpenPath, proto.PairingStatusPath, proto.PairingDevicesPath} {
		resp, err := http.Get(f.public + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Fatalf("public %s: %d", p, resp.StatusCode)
		}
		resp, err = http.Post(f.public+p, "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 405 {
			t.Fatalf("public POST %s: %d", p, resp.StatusCode)
		}
	}
	resp, err := http.Get(f.public + proto.HealthPath)
	if err != nil {
		t.Fatal(err)
	}
	var health struct{ Protocol, Auth int }
	_ = json.NewDecoder(resp.Body).Decode(&health)
	resp.Body.Close()
	if health.Protocol != proto.Version || health.Auth != proto.AuthVersion {
		t.Fatalf("health %+v", health)
	}

	local := wsURL(f.local, proto.WSPath)
	if code := dialStatus(t, local, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + pairMaster}, "Origin": {"http://evil.example"}}}); code != 403 {
		t.Fatalf("local with Origin: %d", code)
	}
	if code := dialStatus(t, local+"?token="+pairMaster, nil); code != 401 {
		t.Fatalf("local query token: %d", code)
	}
	cred, _ := f.pair(t, "laptop")
	if code := dialStatus(t, local, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + cred}}}); code != 401 {
		t.Fatalf("device credential on local: %d", code)
	}
	c, _, err := websocket.Dial(t.Context(), local, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + pairMaster}}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if daemonInfo(t, c).Protocol != proto.Version {
		t.Fatal("local master connection")
	}
	req, _ := http.NewRequest("POST", f.local+proto.PairingOpenPath, nil)
	req.Header.Set("Origin", "http://evil.example")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 || f.s.pairing.status().State != proto.PairIdle {
		t.Fatalf("browser opened a window: %d", resp.StatusCode)
	}
}

func TestPairingFlowAndRevoke(t *testing.T) {
	home := pairHome(t)
	state := privateStateDir(t)
	f := newPairFixture(t, state)
	var st proto.PairingStatus
	f.control(t, "GET", proto.PairingStatusPath, nil, &st)
	if st.State != proto.PairIdle {
		t.Fatalf("window open by default: %+v", st)
	}
	opened := f.open(t)
	if left := time.Until(time.UnixMilli(opened.ExpiresAt)); left <= 0 || left > 2*time.Minute {
		t.Fatalf("ttl %v", left)
	}
	c := f.startPair(t, opened.Invite, "my\x1b[2J laptop\u202e")
	pending, err := readReply(t, c)
	if err != nil || pending.State != proto.PairPending || !regexp.MustCompile(`^\d{6}$`).MatchString(pending.Check) || pending.Credential != "" {
		t.Fatalf("pending %+v %v", pending, err)
	}
	f.control(t, "GET", proto.PairingStatusPath, nil, &st)
	if st.State != proto.PairPending || st.Check != pending.Check || st.Label != "my[2J laptop" {
		t.Fatalf("status %+v", st)
	}
	// The invite is single use: a second client cannot claim it.
	c2 := f.startPair(t, opened.Invite, "other")
	if r, _ := readReply(t, c2); r.State != proto.PairFailed {
		t.Fatalf("reused invite %+v", r)
	}
	wrong := "000000"
	if pending.Check == wrong {
		wrong = "111111"
	}
	if code := f.control(t, "POST", proto.PairingApprovePath, proto.PairingApprove{Check: wrong}, nil); code != 403 {
		t.Fatalf("wrong check %d", code)
	}
	var dev proto.PairedDevice
	if code := f.control(t, "POST", proto.PairingApprovePath, proto.PairingApprove{Check: pending.Check}, &dev); code != 200 {
		t.Fatalf("approve %d", code)
	}
	ok, err := readReply(t, c)
	if err != nil || ok.State != proto.PairApproved || ok.DeviceID != dev.ID || !regexp.MustCompile(`^mogu_dev_[A-Za-z0-9_-]{43}$`).MatchString(ok.Credential) {
		t.Fatalf("approved %+v %v", ok, err)
	}
	cred := ok.Credential
	f.control(t, "GET", proto.PairingStatusPath, nil, &st)
	if st.State != proto.PairIdle {
		t.Fatalf("window left open %+v", st)
	}

	// Only a hash is stored, privately, in the state directory.
	path := devicesPath(state)
	if _, err := os.Lstat(filepath.Join(home, ".config", "mogud")); err == nil {
		t.Fatal("devices stored under ~/.config/mogud")
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("devices file %v %v", info, err)
	}
	if data, _ := os.ReadFile(path); strings.Contains(string(data), cred) || strings.Contains(string(data), strings.TrimPrefix(cred, proto.DeviceCredentialPrefix)) {
		t.Fatal("credential stored in clear")
	}

	// Bearer and the browser subprotocol both work; only mogu.v1 is echoed.
	ws := wsURL(f.public, proto.WSPath)
	bearer, _, err := websocket.Dial(t.Context(), ws, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + cred}}})
	if err != nil {
		t.Fatal(err)
	}
	defer bearer.CloseNow()
	daemonInfo(t, bearer)
	browser, resp, err := websocket.Dial(t.Context(), ws, &websocket.DialOptions{Subprotocols: []string{proto.WSSubprotocol, proto.WSAuthSubprotocolPrefix + cred}})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.CloseNow()
	if browser.Subprotocol() != proto.WSSubprotocol || strings.Contains(strings.Join(resp.Header.Values("Sec-WebSocket-Protocol"), ","), cred) {
		t.Fatalf("subprotocol %q %v", browser.Subprotocol(), resp.Header)
	}
	daemonInfo(t, browser)

	// The pairing survives a restart; the window does not.
	g := newPairFixture(t, state)
	if code := dialStatus(t, wsURL(g.public, proto.WSPath), &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + cred}}}); code != 101 {
		t.Fatalf("after restart %d", code)
	}

	var list proto.PairingDevices
	f.control(t, "GET", proto.PairingDevicesPath, nil, &list)
	if len(list.Devices) != 1 || list.Devices[0].ID != dev.ID {
		t.Fatalf("devices %+v", list)
	}
	if code := f.control(t, "POST", proto.PairingRevokePath, proto.PairingRevoke{ID: "missing"}, nil); code != 404 {
		t.Fatalf("revoke unknown %d", code)
	}
	if code := f.control(t, "POST", proto.PairingRevokePath, proto.PairingRevoke{ID: dev.ID}, nil); code != 200 {
		t.Fatalf("revoke %d", code)
	}
	// Active connections end at once and the credential stops working.
	for _, c := range []*websocket.Conn{bearer, browser} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		for {
			if _, _, err := c.Read(ctx); err != nil {
				break
			}
		}
		if ctx.Err() != nil {
			t.Fatal("revoked connection still open")
		}
		cancel()
	}
	if code := dialStatus(t, ws, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + cred}}}); code != 401 {
		t.Fatalf("revoked credential %d", code)
	}
}

func TestPairingRefusals(t *testing.T) {
	f := newPairFixture(t, "")
	// No window: refused.
	if r, _ := readReply(t, f.startPair(t, "anything", "x")); r.State != proto.PairFailed {
		t.Fatalf("no window %+v", r)
	}
	if code := f.control(t, "POST", proto.PairingApprovePath, proto.PairingApprove{Check: "123456"}, nil); code != 409 {
		t.Fatalf("approve without request %d", code)
	}
	// Wrong invites spend the budget; then even the right one fails.
	opened := f.open(t)
	for range pairInviteGuesses {
		if r, _ := readReply(t, f.startPair(t, "wrong", "x")); r.State != proto.PairFailed {
			t.Fatalf("wrong invite %+v", r)
		}
	}
	if st := f.s.pairing.status(); st.State != proto.PairIdle {
		t.Fatalf("budget spent but window %+v", st)
	}
	if r, _ := readReply(t, f.startPair(t, opened.Invite, "x")); r.State != proto.PairFailed {
		t.Fatalf("closed window accepted %+v", r)
	}

	// A client that leaves cancels its request.
	c := f.startPair(t, f.open(t).Invite, "x")
	if r, _ := readReply(t, c); r.State != proto.PairPending {
		t.Fatal(r)
	}
	c.CloseNow()
	deadline := time.Now().Add(3 * time.Second)
	for f.s.pairing.status().State != proto.PairIdle {
		if time.Now().After(deadline) {
			t.Fatal("disconnect did not cancel the request")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Host cancel fails the waiting client.
	c = f.startPair(t, f.open(t).Invite, "x")
	readReply(t, c)
	f.control(t, "POST", proto.PairingCancelPath, nil, nil)
	if r, _ := readReply(t, c); r.State != proto.PairFailed {
		t.Fatalf("cancelled %+v", r)
	}

	// Expiry closes the window and fails the waiting client.
	now := time.Now()
	f.s.pairing.mu.Lock()
	f.s.pairing.now = func() time.Time { return now }
	f.s.pairing.mu.Unlock()
	c = f.startPair(t, f.open(t).Invite, "x")
	pending, _ := readReply(t, c)
	f.s.pairing.mu.Lock()
	f.s.pairing.now = func() time.Time { return now.Add(pairWindowTTL) }
	f.s.pairing.mu.Unlock()
	if code := f.control(t, "POST", proto.PairingApprovePath, proto.PairingApprove{Check: pending.Check}, nil); code != 409 {
		t.Fatalf("expired approve %d", code)
	}
	if r, _ := readReply(t, c); r.State != proto.PairFailed {
		t.Fatalf("expired %+v", r)
	}
}

func TestPairingUnauthenticatedLimit(t *testing.T) {
	f := newPairFixture(t, "")
	for range pairMaxUnauth {
		c, _, err := websocket.Dial(t.Context(), wsURL(f.public, proto.PairPath), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.CloseNow() })
	}
	if code := dialStatus(t, wsURL(f.public, proto.PairPath), nil); code != 503 {
		t.Fatalf("over limit %d", code)
	}
}

// devicesPath is where a daemon with state directory state keeps its
// paired devices.
func devicesPath(state string) string { return filepath.Join(state, "paired-devices.json") }

// legacyDevicesFile is where earlier versions kept them:
// ~/.config/mogud/pairing/<sha256(state)[:32]>/paired-devices.json.
func legacyDevicesFile(home, state string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(state)))
	return filepath.Join(home, ".config", "mogud", "pairing", hex.EncodeToString(sum[:])[:32], "paired-devices.json")
}

func newDaemonErr(t *testing.T, state string) error {
	t.Helper()
	root := t.TempDir()
	agent := filepath.Join(root, "agent")
	_ = os.MkdirAll(agent, 0o700)
	s, err := New(Config{Token: pairMaster, AgentDir: agent, Cwd: root, NoPlanUsage: true, StateDir: state})
	if err == nil {
		_ = s.Close()
	}
	return err
}

// Unsafe or malformed device files and directories stop the daemon (fail
// closed) and are left as they were: in the state directory, and at the
// legacy ~/.config/mogud location when the state directory has no file.
func TestDevicesFileFailsClosed(t *testing.T) {
	pairHome(t)
	if err := newDaemonErr(t, privateStateDir(t)); err != nil {
		t.Fatalf("clean home: %v", err) // control: only the setups below fail
	}
	mkdirs := func(p string) error { return os.MkdirAll(filepath.Dir(p), 0o700) }
	write := func(p, data string, mode os.FileMode) error {
		if err := mkdirs(p); err != nil {
			return err
		}
		return os.WriteFile(p, []byte(data), mode)
	}
	const empty = `{"devices":[]}`
	unsafeFile := map[string]func(string) error{
		"public":    func(p string) error { return write(p, empty, 0o644) },
		"malformed": func(p string) error { return write(p, `{"devices":[{"id":"a","hash":"zz"}]}`, 0o600) },
		"symlink file": func(p string) error {
			if err := write(p+".real", empty, 0o600); err != nil {
				return err
			}
			return os.Symlink(p+".real", p)
		},
	}
	// In the state directory.
	for name, setup := range unsafeFile {
		pairHome(t)
		state := privateStateDir(t)
		path := devicesPath(state)
		if err := setup(path); err != nil {
			t.Fatal(name, err)
		}
		before, _ := os.ReadFile(path)
		if err := newDaemonErr(t, state); err == nil {
			t.Fatalf("state %s: daemon started", name)
		}
		if after, _ := os.ReadFile(path); string(after) != string(before) {
			t.Fatalf("state %s: devices file changed", name)
		}
	}
	// A state directory others can write.
	open := t.TempDir()
	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := newDaemonErr(t, open); err == nil {
		t.Fatal("open state directory: daemon started")
	}

	// At the legacy location: not migrated, nothing created in the state
	// directory, the legacy file left as it was.
	legacy := map[string]func(string) error{
		"symlink instance": func(p string) error {
			other := t.TempDir()
			if err := write(filepath.Join(other, "paired-devices.json"), empty, 0o600); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(filepath.Dir(p)), 0o700); err != nil {
				return err
			}
			return os.Symlink(other, filepath.Dir(p))
		},
		"open instance": func(p string) error {
			if err := write(p, empty, 0o600); err != nil {
				return err
			}
			return os.Chmod(filepath.Dir(p), 0o755)
		},
		"open mogud": func(p string) error {
			if err := write(p, empty, 0o600); err != nil {
				return err
			}
			return os.Chmod(filepath.Dir(filepath.Dir(filepath.Dir(p))), 0o750)
		},
		"writable config": func(p string) error {
			if err := write(p, empty, 0o600); err != nil {
				return err
			}
			return os.Chmod(filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(p)))), 0o777)
		},
	}
	for name, setup := range unsafeFile {
		legacy[name] = setup
	}
	for name, setup := range legacy {
		home := pairHome(t)
		state := privateStateDir(t)
		path := legacyDevicesFile(home, state)
		if err := setup(path); err != nil {
			t.Fatal(name, err)
		}
		before, _ := os.ReadFile(path)
		if err := newDaemonErr(t, state); err == nil {
			t.Fatalf("legacy %s: daemon started", name)
		}
		if after, _ := os.ReadFile(path); string(after) != string(before) {
			t.Fatalf("legacy %s: devices file changed", name)
		}
		if _, err := os.Lstat(devicesPath(state)); !os.IsNotExist(err) {
			t.Fatalf("legacy %s: state file created: %v", name, err)
		}
	}
	// Without a legacy file, an unsafe ~/.config does not matter.
	home := pairHome(t)
	config := filepath.Join(home, ".config")
	if err := os.MkdirAll(config, 0o777); err != nil || os.Chmod(config, 0o777) != nil {
		t.Fatal(err)
	}
	if err := newDaemonErr(t, privateStateDir(t)); err != nil {
		t.Fatalf("no legacy file: %v", err)
	}
}

// A devices file at the legacy location moves into the state directory
// once: credentials keep working, the legacy file and its now empty
// directories are removed, and a file already in the state directory wins.
func TestPairingDevicesMigrate(t *testing.T) {
	home := pairHome(t)
	// Pair with an in-memory daemon to get a real record and credential.
	f := newPairFixture(t, "")
	t.Setenv("HOME", home)
	cred, id := f.pair(t, "phone")
	f.s.pairing.mu.Lock()
	records := append([]deviceRecord(nil), f.s.pairing.devices...)
	f.s.pairing.mu.Unlock()
	data, _ := json.Marshal(struct {
		Devices []deviceRecord `json:"devices"`
	}{records})

	state := privateStateDir(t)
	legacy := legacyDevicesFile(home, state)
	if err := os.MkdirAll(filepath.Dir(legacy), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, data, 0o600); err != nil {
		t.Fatal(err)
	}
	// Another instance's legacy directory is left alone.
	other := legacyDevicesFile(home, t.TempDir())
	if err := os.MkdirAll(filepath.Dir(other), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, data, 0o600); err != nil {
		t.Fatal(err)
	}

	a := newPairFixture(t, state)
	if !a.s.pairing.valid(id) {
		t.Fatal("migrated device not paired")
	}
	if code := dialStatus(t, wsURL(a.public, proto.WSPath), &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + cred}}}); code != 101 {
		t.Fatalf("migrated credential refused: %d", code)
	}
	st, err := os.Lstat(devicesPath(state))
	if err != nil || st.Mode().Perm() != 0o600 || !st.Mode().IsRegular() {
		t.Fatalf("state file %v %v", st, err)
	}
	if _, err := os.Lstat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy file left: %v", err)
	}
	if _, err := os.Lstat(filepath.Dir(legacy)); !os.IsNotExist(err) {
		t.Fatalf("empty legacy directory left: %v", err)
	}
	if b, err := os.ReadFile(other); err != nil || string(b) != string(data) {
		t.Fatal("another instance's legacy file changed")
	}

	// The state directory's file wins over a legacy one.
	state2 := privateStateDir(t)
	if err := os.WriteFile(devicesPath(state2), []byte(`{"devices":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy2 := legacyDevicesFile(home, state2)
	if err := os.MkdirAll(filepath.Dir(legacy2), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy2, data, 0o600); err != nil {
		t.Fatal(err)
	}
	b := newPairFixture(t, state2)
	if b.s.pairing.valid(id) {
		t.Fatal("legacy file read although the state directory has one")
	}
	if _, err := os.Lstat(legacy2); err != nil {
		t.Fatal("legacy file removed although not migrated")
	}
}

// Each state directory is its own instance: devices are stored per
// instance with private permissions and never shared.
func TestPairingDevicesPerInstance(t *testing.T) {
	pairHome(t)
	stateA, stateB := privateStateDir(t), privateStateDir(t)
	a := newPairFixture(t, stateA)
	cred, id := a.pair(t, "phone")
	path := devicesPath(stateA)
	if st, err := os.Lstat(path); err != nil || st.Mode().Perm() != 0o600 || !st.Mode().IsRegular() {
		t.Fatalf("%s: %v %v", path, st, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file struct{ Devices []map[string]any }
	if err := json.Unmarshal(data, &file); err != nil || len(file.Devices) != 1 {
		t.Fatalf("devices %s %v", data, err)
	}
	for k := range file.Devices[0] {
		if k != "id" && k != "label" && k != "hash" && k != "created" {
			t.Fatalf("unexpected field %q", k)
		}
	}
	if file.Devices[0]["id"] != id || strings.Contains(string(data), strings.TrimPrefix(cred, proto.DeviceCredentialPrefix)) {
		t.Fatalf("stored %s", data)
	}

	// Another instance neither sees nor changes this list.
	b := newPairFixture(t, stateB)
	if code := dialStatus(t, wsURL(b.public, proto.WSPath), &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + cred}}}); code != 401 {
		t.Fatalf("credential accepted by another instance: %d", code)
	}
	b.pair(t, "tablet")
	if after, _ := os.ReadFile(path); string(after) != string(data) {
		t.Fatal("another instance changed the devices file")
	}
	if devicesPath(stateB) == path {
		t.Fatal("instances share a path")
	}
}

// PINs are uniform seven-digit strings; windows are never replaced while
// open, and host requests naming an old window touch nothing.
func TestPairingWindows(t *testing.T) {
	f := newPairFixture(t, "")
	seen := map[string]bool{}
	for range 40 {
		o := f.open(t)
		if !regexp.MustCompile(`^\d{7}$`).MatchString(o.Invite) || o.WindowID == "" || seen[o.WindowID] {
			t.Fatalf("opened %+v", o)
		}
		seen[o.WindowID] = true
		if code := f.control(t, "POST", proto.PairingCancelPath, proto.PairingCancel{WindowID: o.WindowID}, nil); code != 200 {
			t.Fatalf("cancel %d", code)
		}
	}

	old := f.open(t)
	if code := f.control(t, "POST", proto.PairingOpenPath, nil, nil); code != 409 {
		t.Fatalf("second open %d", code)
	}
	var st proto.PairingStatus
	f.control(t, "GET", proto.PairingStatusPath, nil, &st)
	if st.State != proto.PairOpen || st.WindowID != old.WindowID {
		t.Fatalf("status %+v", st)
	}
	f.control(t, "POST", proto.PairingCancelPath, proto.PairingCancel{WindowID: old.WindowID}, nil)

	// A newer window ignores requests that name the old one.
	cur := f.open(t)
	c := f.startPair(t, cur.Invite, "x")
	pending, _ := readReply(t, c)
	if code := f.control(t, "POST", proto.PairingCancelPath, proto.PairingCancel{WindowID: old.WindowID}, nil); code != 409 {
		t.Fatalf("stale cancel %d", code)
	}
	if code := f.control(t, "POST", proto.PairingApprovePath, proto.PairingApprove{Check: pending.Check, WindowID: old.WindowID}, nil); code != 409 {
		t.Fatalf("stale approve %d", code)
	}
	if st := f.s.pairing.status(); st.State != proto.PairPending {
		t.Fatalf("stale request changed the window %+v", st)
	}
	if code := f.control(t, "POST", proto.PairingApprovePath, proto.PairingApprove{Check: pending.Check, WindowID: cur.WindowID}, nil); code != 200 {
		t.Fatalf("approve %d", code)
	}
	if r, _ := readReply(t, c); r.State != proto.PairApproved {
		t.Fatalf("approved %+v", r)
	}
	// Naming a window when none is open is refused too.
	if code := f.control(t, "POST", proto.PairingCancelPath, proto.PairingCancel{WindowID: cur.WindowID}, nil); code != 409 {
		t.Fatalf("cancel after close %d", code)
	}

	// Wrong PINs from different connections share one budget.
	opened := f.open(t)
	for range pairInviteGuesses - 1 {
		if r, _ := readReply(t, f.startPair(t, "0000000", "x")); r.State != proto.PairFailed {
			t.Fatal(r)
		}
	}
	if r, _ := readReply(t, f.startPair(t, opened.Invite, "x")); r.State != proto.PairPending {
		t.Fatalf("right PIN within budget %+v", r)
	}
}

// An attempt that ended can no longer be approved, and an approval handed
// over but never taken is returned so it can be revoked.
func TestPairingAbandonRetiresClaim(t *testing.T) {
	p, _ := newPairing("")
	o, _ := p.open()
	c, _, ok := p.claim(o.Invite, "x")
	if !ok {
		t.Fatal("claim")
	}
	if _, taken := p.abandon(c); taken {
		t.Fatal("nothing to take")
	}
	if _, err := p.approve(c.check, ""); err == nil {
		t.Fatal("approved an abandoned claim")
	}
	o, _ = p.open()
	c, _, _ = p.claim(o.Invite, "y")
	dev, err := p.approve(c.check, o.WindowID)
	if err != nil {
		t.Fatal(err)
	}
	if res, taken := p.abandon(c); !taken || res.id != dev.ID {
		t.Fatalf("untaken approval %+v %v", res, taken)
	}
}

// Shutdown fails a waiting client and refuses new windows.
func TestPairingShutdown(t *testing.T) {
	f := newPairFixture(t, "")
	c := f.startPair(t, f.open(t).Invite, "x")
	if r, _ := readReply(t, c); r.State != proto.PairPending {
		t.Fatal(r)
	}
	_ = f.s.Close()
	if r, err := readReply(t, c); err == nil && r.State != proto.PairFailed {
		t.Fatalf("after shutdown %+v", r)
	}
	if _, err := f.s.pairing.open(); err == nil {
		t.Fatal("opened a window while shutting down")
	}
}
