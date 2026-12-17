package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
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
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/secure"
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
	require.NoError(t, os.MkdirAll(home, 0o700))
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
	require.NoError(t, os.MkdirAll(agent, 0o700))
	s, err := New(Config{Token: pairMaster, AgentDir: agent, Cwd: root, NoPlanUsage: true, StateDir: stateDir})
	require.NoError(t, err)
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
	require.NoError(t, err)
	defer resp.Body.Close()
	if out != nil && resp.StatusCode == 200 {
		require.NoError(t, json.NewDecoder(resp.Body).Decode(out))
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

func readReply(t *testing.T, c *secure.Conn) (proto.PairReply, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, data, err := c.Read(ctx)
	if err != nil {
		return proto.PairReply{}, err
	}
	var r proto.PairReply
	require.NoError(t, json.Unmarshal(data, &r))
	return r, nil
}

func (f *pairFixture) upgrade(t *testing.T, path string) *websocket.Conn {
	t.Helper()
	c, resp, err := websocket.Dial(t.Context(), wsURL(f.public, path), &websocket.DialOptions{Subprotocols: []string{proto.WSSubprotocol}})
	require.NoError(t, err)
	t.Cleanup(func() { c.CloseNow() })
	require.That(t, c.Subprotocol() == proto.WSSubprotocol && strings.Join(resp.Header.Values("Sec-WebSocket-Protocol"), ",") == proto.WSSubprotocol, "unexpected subprotocol")
	return c
}

func (f *pairFixture) connect(t *testing.T, cred string) *secure.Conn {
	t.Helper()
	c, err := secure.Client(t.Context(), f.upgrade(t, proto.WSPath), cred, 128<<20)
	require.NoError(t, err)
	require.That(t, daemonInfo(t, c).Protocol == proto.Version, "unexpected RPC protocol")
	return c
}

func (f *pairFixture) refuseDevice(t *testing.T, cred string) {
	t.Helper()
	_, err := secure.Client(t.Context(), f.upgrade(t, proto.WSPath), cred, 128<<20)
	require.Thatf(t, err == secure.ErrUnauthorized, "unauthorized device: %v", err)
}

func wrongPIN(pin string) string {
	if pin == "0000000" {
		return "0000001"
	}
	return "0000000"
}

func (f *pairFixture) refusePair(t *testing.T, invite string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_, err := secure.PairClient(ctx, f.upgrade(t, proto.PairPath), invite, 4096)
	require.That(t, err != nil && ctx.Err() == nil, "pairing handshake not rejected")
}

// startPair completes CPace and Noise before sending the first JSON request.
func (f *pairFixture) startPair(t *testing.T, invite, label string) *secure.Conn {
	t.Helper()
	c, err := secure.PairClient(t.Context(), f.upgrade(t, proto.PairPath), invite, 4096)
	require.NoError(t, err)
	data, _ := json.Marshal(proto.PairRequest{Invite: invite, Label: label})
	require.NoError(t, c.Write(t.Context(), websocket.MessageText, data))
	return c
}

// pair runs the whole flow and returns the credential and device ID.
func (f *pairFixture) pair(t *testing.T, label string) (string, string) {
	t.Helper()
	c := f.startPair(t, f.open(t).Invite, label)
	pending, err := readReply(t, c)
	require.Thatf(t, err == nil && pending.State == proto.PairPending, "pending %+v %v", pending, err)
	var dev proto.PairedDevice
	if code := f.control(t, "POST", proto.PairingApprovePath, proto.PairingApprove{Check: pending.Check}, &dev); code != 200 {
		t.Fatalf("approve %d", code)
	}
	ok, err := readReply(t, c)
	require.Thatf(t, err == nil && ok.State == proto.PairApproved && ok.DeviceID == dev.ID, "approved %+v %v", ok, err)
	return ok.Credential, ok.DeviceID
}

func dialStatus(t *testing.T, url string, opts *websocket.DialOptions) int {
	t.Helper()
	c, resp, err := websocket.Dial(t.Context(), url, opts)
	if err == nil {
		c.CloseNow()
		return 101
	}
	require.Thatf(t, resp != nil, "dial %s: %v", url, err)
	return resp.StatusCode
}

func daemonInfo(t *testing.T, c messageConn) proto.DaemonInfo {
	t.Helper()
	require.NoError(t, c.Write(t.Context(), websocket.MessageText, []byte(`{"id":1,"method":"`+proto.MethodDaemonInfo+`"}`)))
	for {
		_, data, err := c.Read(t.Context())
		require.NoError(t, err)
		var fr proto.Frame
		_ = json.Unmarshal(data, &fr)
		if fr.ID == 1 {
			var info proto.DaemonInfo
			require.Thatf(t, fr.Error == nil && json.Unmarshal(fr.Result, &info) == nil, "daemon.info %s", data)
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
		require.NoError(t, err)
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Fatalf("public %s: %d", p, resp.StatusCode)
		}
		resp, err = http.Post(f.public+p, "application/json", strings.NewReader("{}"))
		require.NoError(t, err)
		resp.Body.Close()
		if resp.StatusCode != 405 {
			t.Fatalf("public POST %s: %d", p, resp.StatusCode)
		}
	}
	resp, err := http.Get(f.public + proto.HealthPath)
	require.NoError(t, err)
	var health struct{ Protocol, Auth int }
	_ = json.NewDecoder(resp.Body).Decode(&health)
	resp.Body.Close()
	require.Thatf(t, health.Protocol == proto.Version && health.Auth == proto.AuthVersion, "health %+v", health)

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
	require.NoError(t, err)
	defer c.CloseNow()
	require.That(t, daemonInfo(t, c).Protocol == proto.Version, "local master connection")
	req, _ := http.NewRequest("POST", f.local+proto.PairingOpenPath, nil)
	req.Header.Set("Origin", "http://evil.example")
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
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
	require.Thatf(t, st.State == proto.PairIdle, "window open by default: %+v", st)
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
	require.Thatf(t, st.State == proto.PairPending && st.Check == pending.Check && st.Label == "my[2J laptop", "status %+v", st)
	// The invite is single use: a second client cannot claim it.
	f.refusePair(t, opened.Invite)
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
	require.Thatf(t, st.State == proto.PairIdle, "window left open %+v", st)

	// Only a hash is stored, privately, in the state directory.
	path := devicesPath(state)
	if _, err := os.Lstat(filepath.Join(home, ".config", "mogud")); err == nil {
		t.Fatal("devices stored under ~/.config/mogud")
	}
	info, err := os.Lstat(path)
	require.Thatf(t, err == nil && info.Mode().Perm() == 0o600, "devices file %v %v", info, err)
	if data, _ := os.ReadFile(path); strings.Contains(string(data), cred) || strings.Contains(string(data), strings.TrimPrefix(cred, proto.DeviceCredentialPrefix)) {
		t.Fatal("credential stored in clear")
	}

	// A valid credential is no exception to the transport policy.
	for _, path := range []string{proto.WSPath, proto.PairPath} {
		ws := wsURL(f.public, path)
		for name, opts := range map[string]*websocket.DialOptions{
			"none":      nil,
			"bearer":    {HTTPHeader: http.Header{"Authorization": {"Bearer " + cred}}},
			"legacy":    {Subprotocols: []string{"mogu.v1", proto.WSAuthSubprotocolPrefix + cred}},
			"mixed":     {Subprotocols: []string{proto.WSSubprotocol, proto.WSAuthSubprotocolPrefix + cred}},
			"duplicate": {Subprotocols: []string{proto.WSSubprotocol, proto.WSSubprotocol}},
			"alongside": {Subprotocols: []string{proto.WSSubprotocol}, HTTPHeader: http.Header{"Authorization": {"Bearer " + cred}}},
		} {
			if code := dialStatus(t, ws, opts); code != 401 {
				t.Fatalf("%s %s: upgrade status %d", path, name, code)
			}
		}
		if code := dialStatus(t, ws+"?token="+cred, &websocket.DialOptions{Subprotocols: []string{proto.WSSubprotocol}}); code != 401 {
			t.Fatalf("%s: query credential status %d", path, code)
		}
	}
	first, second := f.connect(t, cred), f.connect(t, cred)

	// The pairing survives a restart; the window does not.
	g := newPairFixture(t, state)
	g.connect(t, cred).CloseNow()

	var list proto.PairingDevices
	f.control(t, "GET", proto.PairingDevicesPath, nil, &list)
	require.Thatf(t, len(list.Devices) == 1 && list.Devices[0].ID == dev.ID, "devices %+v", list)
	if code := f.control(t, "POST", proto.PairingRevokePath, proto.PairingRevoke{ID: "missing"}, nil); code != 404 {
		t.Fatalf("revoke unknown %d", code)
	}
	if code := f.control(t, "POST", proto.PairingRevokePath, proto.PairingRevoke{ID: dev.ID}, nil); code != 200 {
		t.Fatalf("revoke %d", code)
	}
	// Active connections end at once and the credential stops working.
	for _, c := range []*secure.Conn{first, second} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		for {
			if _, _, err := c.Read(ctx); err != nil {
				break
			}
		}
		require.That(t, ctx.Err() == nil, "revoked connection still open")
		cancel()
	}
	f.refuseDevice(t, cred)
}

func TestPairingRevokeDuringHandshake(t *testing.T) {
	f := newPairFixture(t, "")
	cred, id := f.pair(t, "tablet")
	// The HTTP upgrade may already have snapshotted the old verifier.
	ws := f.upgrade(t, proto.WSPath)
	require.NoError(t, f.s.revokeDevice(id))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	c, err := secure.Client(ctx, ws, cred, 4096)
	if err == nil {
		// The encrypted handshake ACK confirms key possession only. Even
		// then, the connection may never issue a request after revocation.
		if err = c.Write(ctx, websocket.MessageText, []byte(`{"id":1,"method":"daemon.info"}`)); err == nil {
			_, _, err = c.Read(ctx)
		}
	}
	require.That(t, err != nil && ctx.Err() == nil, "revoked handshake admitted")
}

// A pre-encryption devices file is enough: no pairing window, new device
// record, storage rewrite or manual approval is needed during the upgrade.
func TestPairingExistingDevice(t *testing.T) {
	pairHome(t)
	state := privateStateDir(t)
	cred := "mogu_dev_" + strings.Repeat("a", 43)
	hash := sha256.Sum256([]byte(cred))
	record := `{"devices":[{"id":"0123456789abcdef","label":"old","hash":"` + hex.EncodeToString(hash[:]) + `","created":1735689600000}]}`
	require.NoError(t, os.WriteFile(devicesPath(state), []byte(record), 0o600))
	f := newPairFixture(t, state)
	f.connect(t, cred).CloseNow()
	f.connect(t, cred).CloseNow()
	require.That(t, f.s.pairing.status().State == proto.PairIdle, "opened a pairing window")
	data, err := os.ReadFile(devicesPath(state))
	require.NoError(t, err)
	require.That(t, string(data) == record, "rewrote existing device file")
}

func TestPairingRejectsPlaintext(t *testing.T) {
	f := newPairFixture(t, "")
	o := f.open(t)
	pair, _ := json.Marshal(proto.PairRequest{Invite: o.Invite, Label: "test"})
	for path, message := range map[string][]byte{
		proto.WSPath:   []byte(`{"id":1,"method":"daemon.info"}`),
		proto.PairPath: pair,
	} {
		raw := f.upgrade(t, path)
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		require.NoError(t, raw.Write(ctx, websocket.MessageText, message))
		_, _, err := raw.Read(ctx)
		require.Thatf(t, err != nil && ctx.Err() == nil, "%s returned a response to plaintext", path)
		cancel()
	}
	require.That(t, f.s.pairing.status().State == proto.PairOpen, "plaintext claimed PIN")
}

func TestPairingRefusals(t *testing.T) {
	f := newPairFixture(t, "")
	// No window: refused.
	f.refusePair(t, "1234567")
	if code := f.control(t, "POST", proto.PairingApprovePath, proto.PairingApprove{Check: "123456"}, nil); code != 409 {
		t.Fatalf("approve without request %d", code)
	}
	// Wrong invites spend the budget; then even the right one fails.
	opened := f.open(t)
	for range pairInviteGuesses {
		f.refusePair(t, wrongPIN(opened.Invite))
	}
	waitPairIdle(t, f)
	f.refusePair(t, opened.Invite)

	// A client that leaves cancels its request.
	c := f.startPair(t, f.open(t).Invite, "x")
	if r, _ := readReply(t, c); r.State != proto.PairPending {
		t.Fatal(r)
	}
	c.CloseNow()
	waitPairIdle(t, f)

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

func waitPairIdle(t *testing.T, f *pairFixture) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for f.s.pairing.status().State != proto.PairIdle {
		require.That(t, !time.Now().After(deadline), "window not closed")
		time.Sleep(10 * time.Millisecond)
	}
}

func TestPairingUnauthenticatedLimit(t *testing.T) {
	f := newPairFixture(t, "")
	var stalled []*websocket.Conn
	for path, limit := range map[string]int{proto.PairPath: pairMaxUnauth, proto.WSPath: cap(f.s.rpcSlots)} {
		for range limit {
			stalled = append(stalled, f.upgrade(t, path))
		}
		if code := dialStatus(t, wsURL(f.public, path), &websocket.DialOptions{Subprotocols: []string{proto.WSSubprotocol}}); code != 503 {
			t.Fatalf("%s over limit %d", path, code)
		}
	}
	require.NoError(t, f.s.Close())
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for _, c := range stalled {
		_, _, err := c.Read(ctx)
		require.That(t, err != nil && ctx.Err() == nil, "stalled handshake survived shutdown")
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
	require.NoError(t, os.Chmod(open, 0o777))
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
	maps.Copy(legacy, unsafeFile)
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

func TestPairingDeviceFileSizeLimit(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(map[bool]string{false: "approve", true: "migrate"}[legacy], func(t *testing.T) {
			home := pairHome(t)
			state := privateStateDir(t)
			path := devicesPath(state)
			if legacy {
				path = legacyDevicesFile(home, state)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
			}
			// A compact registry can fit at the read limit while indentation
			// alone would make the replacement impossible to load.
			const limit = 1 << 20
			header := `{"devices":[{"id":"existing","hash":"` + strings.Repeat("a", 64) + `","label":"`
			const suffix = `"}]}`
			original := header + strings.Repeat("x", limit-len(header)-len(suffix)) + suffix
			require.NoError(t, os.WriteFile(path, []byte(original), 0600))
			p, err := newPairing(state)
			if legacy {
				require.That(t, err != nil && p == nil, "oversized migration accepted")
				_, err = os.Lstat(devicesPath(state))
				require.That(t, os.IsNotExist(err), "published an unreadable registry")
			} else {
				require.NoError(t, err)
				o, err := p.open()
				require.NoError(t, err)
				w := p.reserve()
				claim, _, ok := p.claim(w, o.Invite, "new")
				p.finish(w)
				require.That(t, ok, "claim failed")
				dev, err := p.approve(claim.check, o.WindowID)
				require.That(t, err != nil && dev.ID == "" && len(p.devices) == 1, "oversized approval took effect")
				select {
				case _, sent := <-claim.result:
					require.That(t, !sent, "handed out a credential after a failed save")
				default:
					t.Fatal("claim remained open")
				}
				restarted, err := newPairing(state)
				require.NoError(t, err)
				require.That(t, restarted.valid("existing"), "lost the existing device")
			}
			after, err := os.ReadFile(path)
			require.NoError(t, err)
			require.That(t, string(after) == original, "replaced the original registry")
		})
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
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o700))
	require.NoError(t, os.WriteFile(legacy, data, 0o600))
	// Another instance's legacy directory is left alone.
	other := legacyDevicesFile(home, t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Dir(other), 0o700))
	require.NoError(t, os.WriteFile(other, data, 0o600))

	a := newPairFixture(t, state)
	require.That(t, a.s.pairing.valid(id), "migrated device not paired")
	a.connect(t, cred).CloseNow()
	st, err := os.Lstat(devicesPath(state))
	require.Thatf(t, err == nil && st.Mode().Perm() == 0o600 && st.Mode().IsRegular(), "state file %v %v", st, err)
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
	require.NoError(t, os.WriteFile(devicesPath(state2), []byte(`{"devices":[]}`), 0o600))
	legacy2 := legacyDevicesFile(home, state2)
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy2), 0o700))
	require.NoError(t, os.WriteFile(legacy2, data, 0o600))
	b := newPairFixture(t, state2)
	require.That(t, !b.s.pairing.valid(id), "legacy file read although the state directory has one")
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
	require.NoError(t, err)
	var file struct{ Devices []map[string]any }
	if err := json.Unmarshal(data, &file); err != nil || len(file.Devices) != 1 {
		t.Fatalf("devices %s %v", data, err)
	}
	for k := range file.Devices[0] {
		require.Thatf(t, k == "id" || k == "label" || k == "hash" || k == "created", "unexpected field %q", k)
	}
	require.Thatf(t, file.Devices[0]["id"] == id && !strings.Contains(string(data), strings.TrimPrefix(cred, proto.DeviceCredentialPrefix)), "stored %s", data)

	// Another instance neither sees nor changes this list.
	b := newPairFixture(t, stateB)
	b.refuseDevice(t, cred)
	b.pair(t, "tablet")
	if after, _ := os.ReadFile(path); string(after) != string(data) {
		t.Fatal("another instance changed the devices file")
	}
	require.That(t, devicesPath(stateB) != path, "instances share a path")
}

// PINs are uniform seven-digit strings; windows are never replaced while
// open, and host requests naming an old window touch nothing.
func TestPairingWindows(t *testing.T) {
	f := newPairFixture(t, "")
	seen := map[string]bool{}
	for range 40 {
		o := f.open(t)
		require.Thatf(t, regexp.MustCompile(`^\d{7}$`).MatchString(o.Invite) && o.WindowID != "" && !seen[o.WindowID], "opened %+v", o)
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
	require.Thatf(t, st.State == proto.PairOpen && st.WindowID == old.WindowID, "status %+v", st)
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
		f.refusePair(t, wrongPIN(opened.Invite))
	}
	if r, _ := readReply(t, f.startPair(t, opened.Invite, "x")); r.State != proto.PairPending {
		t.Fatalf("right PIN within budget %+v", r)
	}
}

func TestPairingReservationBoundToWindow(t *testing.T) {
	f := newPairFixture(t, "")
	old := f.open(t)
	c, err := secure.PairClient(t.Context(), f.upgrade(t, proto.PairPath), old.Invite, 4096)
	require.NoError(t, err)
	require.NoError(t, f.s.pairing.cancel(old.WindowID))
	cur := f.open(t)
	// Even the correct PIN in the encrypted request cannot make an old
	// handshake claim a replacement window.
	data, _ := json.Marshal(proto.PairRequest{Invite: cur.Invite, Label: "stale"})
	require.NoError(t, c.Write(t.Context(), websocket.MessageText, data))
	r, err := readReply(t, c)
	require.NoError(t, err)
	require.That(t, r.State == proto.PairFailed, "stale handshake claimed a new window")
	require.That(t, f.s.pairing.status().State == proto.PairOpen, "new window affected")
}

func TestPairingReservationBudget(t *testing.T) {
	f := newPairFixture(t, "")
	o := f.open(t)
	// Hold an earlier reservation alongside the remaining failed handshakes.
	c, err := secure.PairClient(t.Context(), f.upgrade(t, proto.PairPath), o.Invite, 4096)
	require.NoError(t, err)
	for range pairInviteGuesses - 1 {
		f.refusePair(t, wrongPIN(o.Invite))
	}
	f.refusePair(t, o.Invite) // cannot obtain a sixth CPace response
	data, _ := json.Marshal(proto.PairRequest{Invite: o.Invite, Label: "reserved"})
	require.NoError(t, c.Write(t.Context(), websocket.MessageText, data))
	r, err := readReply(t, c)
	require.NoError(t, err)
	require.That(t, r.State == proto.PairPending, "in-flight valid reservation rejected")
	c.CloseNow()
	waitPairIdle(t, f)

	// Abandoning even a successful handshake before the request does not
	// refund the guess. When the final one leaves, the window closes.
	o = f.open(t)
	for range pairInviteGuesses {
		c, err := secure.PairClient(t.Context(), f.upgrade(t, proto.PairPath), o.Invite, 4096)
		require.NoError(t, err)
		c.CloseNow()
	}
	waitPairIdle(t, f)
}

// An attempt that ended can no longer be approved, and an approval handed
// over but never taken is returned so it can be revoked.
func TestPairingAbandonRetiresClaim(t *testing.T) {
	p, _ := newPairing("")
	o, _ := p.open()
	w := p.reserve()
	c, _, ok := p.claim(w, o.Invite, "x")
	p.finish(w)
	require.That(t, ok, "claim")
	if _, taken := p.abandon(c); taken {
		t.Fatal("nothing to take")
	}
	if _, err := p.approve(c.check, ""); err == nil {
		t.Fatal("approved an abandoned claim")
	}
	o, _ = p.open()
	w = p.reserve()
	c, _, _ = p.claim(w, o.Invite, "y")
	p.finish(w)
	dev, err := p.approve(c.check, o.WindowID)
	require.NoError(t, err)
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
