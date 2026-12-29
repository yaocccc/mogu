//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPairBooleanDispatch(t *testing.T) {
	for _, arg := range []string{"--pair", "-pair=true", "--pair=1", "--pair=t", "-pair=T", "--pair=True", "--pair=TRUE"} {
		var stderr bytes.Buffer
		err := run(t.Context(), []string{arg, "--help"}, io.Discard, &stderr)
		if err != nil || !strings.HasPrefix(stderr.String(), pairWaitUsage) {
			t.Errorf("%s did not select pairing help: %v", arg, err)
		}
	}
	for _, arg := range []string{"--pair=false", "--pair=0", "--pair=FALSE", "--pair=bad", "---pair=true"} {
		require.That(t, !pairArg(arg), "unexpected pairing request", arg)
	}
}

const (
	testPairInvite             = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmn-_0"
	testPairInviteNonCanonical = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmn-_1"
)

// fakeControl is a stand-in for the daemon's private control socket.
type fakeControl struct {
	mu       sync.Mutex
	state    string
	window   string
	invite   string
	expires  int64
	check    string
	label    string
	approved []proto.PairingApprove
	cancels  []proto.PairingCancel
	noID     bool               // behave like a daemon without window IDs
	onOpen   func(*fakeControl) // change the status after returning the original window
}

func (f *fakeControl) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case proto.PairingOpenPath:
		f.state, f.window, f.expires = proto.PairOpen, "w1", time.Now().Add(2*time.Minute).UnixMilli()
		invite := f.invite
		if invite == "" {
			invite = testPairInvite
		}
		if f.noID {
			json.NewEncoder(w).Encode(map[string]any{"invite": invite, "expiresAt": f.expires})
		} else {
			json.NewEncoder(w).Encode(proto.PairingOpened{Invite: invite, ExpiresAt: f.expires, WindowID: f.window})
		}
		if f.onOpen != nil {
			f.onOpen(f)
		}
	case proto.PairingStatusPath:
		s := proto.PairingStatus{State: f.state, ExpiresAt: f.expires}
		if !f.noID {
			s.WindowID = f.window
		}
		if f.state == proto.PairPending {
			s.Label, s.Check = f.label, f.check
		}
		json.NewEncoder(w).Encode(s)
	case proto.PairingApprovePath:
		var body proto.PairingApprove
		json.NewDecoder(r.Body).Decode(&body)
		f.approved = append(f.approved, body)
		if body.Check != f.check {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"error":"check code does not match"}`)
			return
		}
		f.state = proto.PairIdle
		io.WriteString(w, `{}`)
	case proto.PairingCancelPath:
		var body proto.PairingCancel
		json.NewDecoder(r.Body).Decode(&body)
		f.cancels = append(f.cancels, body)
		f.state = proto.PairIdle
		io.WriteString(w, `{}`)
	default:
		http.NotFound(w, r)
	}
}

func pendingDevice(f *fakeControl) {
	f.state, f.check, f.label = proto.PairPending, "123456", "phone\x1b[2J\u202e"
}

// pairFixture serves f on dir/daemon.sock and publishes a loopback endpoint.
func pairFixture(t *testing.T, f *fakeControl) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "mpw")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	l, err := net.Listen("unix", filepath.Join(dir, proto.LocalSocketFile))
	require.NoError(t, err)
	srv := &http.Server{Handler: f}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	if err = endpoint.Write(dir, proto.Endpoint{PID: 1, URL: "ws://127.0.0.1:8765/ws", URLs: []string{"ws://127.0.0.1:8765/ws"}, Token: "MASTER-SECRET"}); err != nil {
		t.Fatal(err)
	}
	return dir
}

type waitResult struct {
	out string
	err error
}

// Only the waiter touches the buffer. The test can send the next keys
// once it knows the previous input was processed, not merely written.
type waitOutput struct {
	buf    bytes.Buffer
	marker string
	seen   chan struct{}
}

func (o *waitOutput) Write(p []byte) (int, error) {
	n, err := o.buf.Write(p)
	if o.marker != "" && bytes.Contains(o.buf.Bytes(), []byte(o.marker)) {
		o.marker = ""
		close(o.seen)
	}
	return n, err
}

func startWait(t *testing.T, ctx context.Context, dir, initial, marker string, extra ...string) (*os.File, chan waitResult) {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { r.Close(); w.Close() })
	_, err = w.WriteString(initial)
	require.NoError(t, err)
	done := make(chan waitResult, 1)
	out := &waitOutput{marker: marker, seen: make(chan struct{})}
	go func() {
		err := runPairWait(ctx, append([]string{"--state-dir", dir}, extra...), r, out, io.Discard)
		done <- waitResult{out.buf.String(), err}
	}()
	if marker != "" {
		select {
		case <-out.seen:
		case res := <-done:
			t.Fatalf("waiter finished before %q: %v", marker, res.err)
		case <-time.After(3 * time.Second):
			t.Fatalf("waiter did not print %q", marker)
		}
	}
	return w, done
}

func finish(t *testing.T, done chan waitResult) waitResult {
	t.Helper()
	select {
	case r := <-done:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("waiter did not finish")
	}
	return waitResult{}
}

type pairKeySteps []string

func (s *pairKeySteps) wait(time.Duration) ([]byte, error) {
	if len(*s) == 0 {
		return nil, io.EOF
	}
	key := (*s)[0]
	*s = (*s)[1:]
	return []byte(key), nil
}

func TestPairWaitIgnoresEarlyDigits(t *testing.T) {
	// Poll between scripted reads so the request cannot race the early digits.
	old := pairStatusEvery
	pairStatusEvery = 0
	defer func() { pairStatusEvery = old }()
	keys := pairKeySteps{"999", "123456\r"}
	var approvals int
	var out bytes.Buffer
	approved := false
	call := func(method, path string, body, result any) error {
		switch path {
		case proto.PairingStatusPath:
			s := result.(*proto.PairingStatus)
			s.State, s.WindowID = proto.PairOpen, "w1"
			if len(keys) < 2 {
				s.State, s.Check = proto.PairPending, "123456"
			}
		case proto.PairingApprovePath:
			approvals++
			require.That(t, method == http.MethodPost && body == (proto.PairingApprove{Check: "123456", WindowID: "w1"}), "wrong approval")
		default:
			t.Fatal("unexpected call", path)
		}
		return nil
	}
	require.NoError(t, waitPairing(t.Context(), &keys, &out, false, call, proto.PairingOpened{WindowID: "w1"}, &approved))
	before, _, prompted := strings.Cut(out.String(), "Check code: 123456")
	require.That(t, prompted && !strings.Contains(before, "9"), "early digits were echoed before the request")
	require.That(t, approved && approvals == 1 && len(keys) == 0, "early digits interfered with approval")
}

func TestPairWaitTerminal(t *testing.T) {
	for _, tc := range []struct{ key, result string }{
		{"y", "Device approved"}, {"n", "Device rejected"}, {"\x1b", "Pairing cancelled"},
	} {
		t.Run(tc.result, func(t *testing.T) {
			master, tty, err := pty.Open()
			require.NoError(t, err)
			defer master.Close()
			defer tty.Close()
			f := &fakeControl{onOpen: pendingDevice}
			dir := pairFixture(t, f)
			e, err := endpoint.Read(dir)
			require.NoError(t, err)
			e.Web = true
			require.NoError(t, endpoint.Write(dir, e))
			// Even when the first poll already has a device, queued input
			// must not approve it before the host can compare both codes.
			_, err = master.WriteString("y")
			require.NoError(t, err)
			done := make(chan error, 1)
			go func() {
				done <- runPairWait(t.Context(), []string{"--state-dir", dir}, tty, tty, io.Discard)
			}()
			var output strings.Builder
			readUntil := func(marker string) {
				t.Helper()
				for !strings.Contains(output.String(), marker) {
					b, err := fileKeys(master).wait(3 * time.Second)
					require.NoError(t, err)
					require.Thatf(t, len(b) > 0, "missing %q", marker)
					output.Write(b)
				}
			}
			readUntil("Esc cancel")
			out := output.String()
			require.That(t, strings.Count(out, "#pin=") == 1, "terminal should show only the QR link")
			for _, want := range []string{"PIN: " + testPairInvite + "\x1b[0m\r\nExpires in:", "Link: http://127.0.0.1:8765/#pin=" + testPairInvite, "Check code: 123456", "both devices", "y approve", "n reject"} {
				require.Thatf(t, strings.Contains(out, want), "missing %q in:\n%q", want, out)
			}
			_, err = master.WriteString(tc.key)
			require.NoError(t, err)
			readUntil(tc.result)
			require.NoError(t, <-done)
			f.mu.Lock()
			defer f.mu.Unlock()
			if tc.key == "y" {
				require.That(t, len(f.approved) == 1 && f.approved[0] == (proto.PairingApprove{Check: "123456", WindowID: "w1"}) && len(f.cancels) == 0, "wrong approval")
			} else {
				require.That(t, len(f.approved) == 0 && len(f.cancels) == 1 && f.cancels[0].WindowID == "w1", "wrong cancellation")
			}
		})
	}
}

func TestPairWaitApprovesTypedCheck(t *testing.T) {
	f := &fakeControl{onOpen: pendingDevice}
	dir := pairFixture(t, f)
	const retry = "That is not the check code"
	// Piped input still requires the full code; y must not approve.
	in, done := startWait(t, t.Context(), dir, "y\n654321\r", retry)
	f.mu.Lock()
	sent := len(f.approved)
	f.mu.Unlock()
	require.That(t, sent == 0, "wrong check was sent for approval")
	_, err := in.WriteString("12345")
	require.NoError(t, err)
	_, err = in.WriteString("6\r")
	require.NoError(t, err)
	res := finish(t, done)
	require.That(t, res.err == nil, res.err)
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Thatf(t, len(f.approved) == 1 && f.approved[0] == (proto.PairingApprove{Check: "123456", WindowID: "w1"}), "approvals %+v", f.approved)
	require.Thatf(t, len(f.cancels) == 0, "approved window cancelled: %+v", f.cancels)
	require.That(t, strings.Count(res.out, retry) == 1 && strings.Contains(res.out, "654321\n"+retry), "wrong check was not refused locally exactly once")
	for _, want := range []string{"PIN: " + testPairInvite, "Link: ws://127.0.0.1:8765/ws#pin=" + testPairInvite, "Check code: 123456", "Device approved", "loopback"} {
		require.Thatf(t, strings.Contains(res.out, want), "output lacks %q:\n%s", want, res.out)
	}
	require.Thatf(t, !strings.ContainsAny(res.out, "\x1b\u202e") && !strings.Contains(res.out, "MASTER-SECRET"), "unsafe output:\n%q", res.out)
}

func TestPairWaitCancels(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop func(in *os.File, cancel context.CancelFunc)
	}{
		{"esc", func(in *os.File, _ context.CancelFunc) { in.WriteString("\x1b") }},
		{"ctrl+c byte", func(in *os.File, _ context.CancelFunc) { in.WriteString("\x03") }},
		{"signal", func(_ *os.File, cancel context.CancelFunc) { cancel() }},
		{"eof", func(in *os.File, _ context.CancelFunc) { in.Close() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeControl{onOpen: pendingDevice}
			dir := pairFixture(t, f)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			// The echoed digit proves the arrow did not act as Esc.
			in, done := startWait(t, ctx, dir, "\x1b[A7", "to approve: 7")
			tc.stop(in, cancel)
			res := finish(t, done)
			f.mu.Lock()
			defer f.mu.Unlock()
			require.Thatf(t, res.err == nil && strings.Contains(res.out, "cancelled"), "%v\n%s", res.err, res.out)
			require.Thatf(t, len(f.cancels) == 1 && f.cancels[0].WindowID == "w1" && len(f.approved) == 0, "cancels %+v approvals %+v", f.cancels, f.approved)
		})
	}
}

// Another waiter's window is never cancelled; a daemon without window IDs
// is matched on the expiry.
func TestPairWaitWindowIdentity(t *testing.T) {
	for _, tc := range []struct {
		name    string
		noID    bool
		replace func(*fakeControl)
	}{
		{"changed ID", false, func(f *fakeControl) { f.window = "w2" }},
		{"changed legacy expiry", true, func(f *fakeControl) { f.expires++ }},
		{"same legacy expiry", true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeControl{noID: tc.noID, onOpen: tc.replace}
			dir := pairFixture(t, f)
			_, done := startWait(t, t.Context(), dir, "\x1b", "")
			res := finish(t, done)
			f.mu.Lock()
			defer f.mu.Unlock()
			require.That(t, len(f.approved) == 0, "unexpected approval")
			if tc.replace != nil {
				require.That(t, res.err != nil && strings.Contains(res.err.Error(), "closed"), res.err)
				require.Thatf(t, len(f.cancels) == 0, "cancelled a window that is not ours: %+v", f.cancels)
				return
			}
			require.NoError(t, res.err)
			require.Thatf(t, len(f.cancels) == 1 && f.cancels[0].WindowID == "", "cancels %+v", f.cancels)
		})
	}
}

func TestPairWaitEmbeddedWeb(t *testing.T) {
	const local = "ws://127.0.0.1:8765/ws"
	const lan = "ws://192.168.1.2:8765/ws"
	listeners := []string{local, lan, "ws://10.0.0.2:8765/ws"}
	out := pairShareWeb(t, true, listeners, "")
	const link = "http://192.168.1.2:8765/#pin=" + testPairInvite
	var qr strings.Builder
	require.NoError(t, writeQR(&qr, link, false))
	for _, want := range []string{"PIN: " + testPairInvite, "Link: " + lan + "#pin=" + testPairInvite, "WebUI: " + link, "Also reachable at: " + listeners[2], qr.String(), "Expires in:", "trusted private network", "camera app"} {
		require.That(t, strings.Contains(out, want), "missing direct Web link, QR or safety note")
	}
	for _, bad := range []string{"#daemon=", "loopback", "[l]"} {
		require.Thatf(t, !strings.Contains(out, bad), "unexpected %q", bad)
	}
	out = pairShareWeb(t, true, []string{local}, "")
	require.That(t, strings.Contains(out, "Link: "+local+"#pin="+testPairInvite) && strings.Contains(out, "WebUI: http://127.0.0.1:8765/#pin="+testPairInvite) && strings.Contains(out, "loopback"), "missing loopback warning or link")
	// Native ws(s) override does not imply a WebUI even on an embedded build.
	out = pairShareWeb(t, true, listeners, "", "--url", "wss://proxy.example/ws")
	require.That(t, strings.Contains(out, "Link: wss://proxy.example/ws#pin="+testPairInvite) && !strings.Contains(out, "WebUI:") && !strings.Contains(out, "https://proxy.example"), "ws(s) --url must not imply a Web UI")
	// HTTP(S) root override generates direct #pin= short link and same-origin ws(s) link.
	out = pairShareWeb(t, true, listeners, "", "--url", "http://192.168.1.3:9000")
	require.That(t, strings.Contains(out, "Link: ws://192.168.1.3:9000/ws#pin="+testPairInvite) && strings.Contains(out, "WebUI: http://192.168.1.3:9000/#pin="+testPairInvite) && !strings.Contains(out, "#daemon="), "http root --url override wrong")
}

func TestPairWaitWebLinkAndQR(t *testing.T) {
	out := pairShare(t, nil, "", "--url", "HTTPS://Mogu.Example:8443")
	wantWeb := "https://mogu.example:8443/#pin=" + testPairInvite
	var qr strings.Builder
	require.NoError(t, writeQR(&qr, wantWeb, false))
	require.Thatf(t, strings.Contains(out, "Link: wss://mogu.example:8443/ws#pin="+testPairInvite) && strings.Contains(out, "WebUI: "+wantWeb) && strings.Contains(out, qr.String()) && !strings.Contains(out, "loopback") && !strings.Contains(out, "#daemon="), "links:\n%s", out)
	// The QR has its quiet zone: blank rows above the symbol.
	lines := strings.Split(out, "\n")
	start := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "WebUI: ") {
			start = i + 1
		}
	}
	require.Thatf(t, start >= 0 && strings.TrimSpace(lines[start]) == "" && strings.TrimSpace(lines[start+1]) == "" && strings.ContainsAny(lines[start+2], "█▀▄"), "QR quiet zone missing:\n%s", strings.Join(lines[start:start+4], "\n"))
}

// Plain http:// and ws:// on private addresses warn that nothing is encrypted;
// http:// root adds the camera app hint while ws:// does not.
func TestPairWaitPrivateHTTP(t *testing.T) {
	out := pairShare(t, nil, "", "--url", "http://10.20.30.40:8765/")
	wantWeb := "http://10.20.30.40:8765/#pin=" + testPairInvite
	for _, want := range []string{"Link: ws://10.20.30.40:8765/ws#pin=" + testPairInvite, "WebUI: " + wantWeb, "trusted private network", "camera app"} {
		require.Thatf(t, strings.Contains(out, want), "output lacks %q:\n%s", want, out)
	}
	require.Thatf(t, !strings.Contains(out, "loopback") && !strings.Contains(out, "#daemon="), "unexpected output:\n%s", out)

	out = pairShare(t, nil, "", "--url", "ws://10.147.83.2:8765")
	for _, want := range []string{"Link: ws://10.147.83.2:8765/ws#pin=" + testPairInvite, "trusted private network"} {
		require.Thatf(t, strings.Contains(out, want), "output lacks %q:\n%s", want, out)
	}
	require.Thatf(t, !strings.Contains(out, "WebUI:") && !strings.Contains(out, "camera app") && !strings.Contains(out, "loopback"), "unexpected output:\n%s", out)
}

func TestPairWaitOversizedQR(t *testing.T) {
	f := &fakeControl{state: proto.PairIdle}
	dir := pairFixture(t, f)
	url := "wss://proxy.example/" + strings.Repeat("p", 2500) + "/ws"
	_, done := startWait(t, t.Context(), dir, "\x1b", "", "--url", url)
	res := finish(t, done)
	require.That(t, res.err != nil && strings.Contains(res.err.Error(), "QR code"), "expected an error for a link too large to encode")
	require.That(t, !strings.Contains(res.err.Error(), testPairInvite) && !strings.Contains(res.err.Error(), url), "error included share details")
	require.That(t, res.out == "", "printed an unusable invitation before QR generation failed")
	f.mu.Lock()
	defer f.mu.Unlock()
	require.That(t, f.state == proto.PairIdle && len(f.approved) == 0, "QR failure left a live pairing window")
	require.That(t, len(f.cancels) == 1 && f.cancels[0].WindowID == "w1", "wrong cancellation after QR failure")
}

func TestPairWaitRejectsInvalidInvite(t *testing.T) {
	for _, bad := range []string{
		"0142746",
		testPairInvite[:42],
		testPairInvite + "A",
		testPairInvite + "=",
		testPairInviteNonCanonical,
		"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmn+/0",
	} {
		t.Run(bad, func(t *testing.T) {
			f := &fakeControl{state: proto.PairIdle, invite: bad}
			dir := pairFixture(t, f)
			var out bytes.Buffer
			ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
			defer cancel()
			err := runPairWait(ctx, []string{"--state-dir", dir}, nil, &out, io.Discard)
			require.Thatf(t, err != nil && strings.Contains(err.Error(), "invalid reply"), "%q: err=%v out=%q", bad, err, out.String())
			require.Thatf(t, out.Len() == 0, "%q printed before rejection: %q", bad, out.String())
			f.mu.Lock()
			cancels := len(f.cancels)
			f.mu.Unlock()
			require.Thatf(t, cancels == 1, "%q did not cancel opened window", bad)
		})
	}
}

// Without --url, the daemon's first private listen address is shared and the
// others are listed; legacy publicUrl/webUrl fields in mogud.json are ignored.
func TestPairWaitDefaults(t *testing.T) {
	out := pairShare(t, []string{"ws://127.0.0.1:8765/ws", "ws://192.168.31.141:8765/ws", "ws://10.147.83.2:8765/ws"}, "")
	for _, want := range []string{"Link: ws://192.168.31.141:8765/ws#pin=", "Also reachable at: ws://10.147.83.2:8765/ws", "trusted private network"} {
		require.Thatf(t, strings.Contains(out, want), "output lacks %q:\n%s", want, out)
	}
	require.Thatf(t, !strings.Contains(out, "Also reachable at: ws://127.0.0.1") && !strings.Contains(out, "camera app") && !strings.Contains(out, "MASTER-SECRET"), "unexpected:\n%s", out)

	// Only loopback: shared with the note.
	out = pairShare(t, []string{"ws://127.0.0.1:8765/ws"}, "")
	require.Thatf(t, strings.Contains(out, "Link: ws://127.0.0.1:8765/ws#pin=") && strings.Contains(out, "loopback"), "loopback:\n%s", out)

	// Legacy publicUrl/webUrl in mogud.json are not read.
	const conf = `{"publicUrl":"wss://mogu.example/ws","webUrl":"https://web.example/"}`
	out = pairShare(t, []string{"ws://192.168.31.141:8765/ws"}, conf)
	require.Thatf(t, strings.Contains(out, "Link: ws://192.168.31.141:8765/ws#pin=") && !strings.Contains(out, "mogu.example") && !strings.Contains(out, "web.example"), "legacy config should be ignored:\n%s", out)
}

// pairShare runs a waiter against a daemon listening on urls, with an
// optional mogud.json, cancels it and returns the output.
func pairShare(t *testing.T, urls []string, config string, args ...string) string {
	t.Helper()
	return pairShareWeb(t, false, urls, config, args...)
}

func pairShareWeb(t *testing.T, embedded bool, urls []string, config string, args ...string) string {
	t.Helper()
	f := &fakeControl{state: proto.PairIdle}
	dir := pairFixture(t, f)
	require.NoError(t, endpoint.Write(dir, proto.Endpoint{PID: 1, URL: "ws://127.0.0.1:8765/ws", URLs: urls, Web: embedded, Token: "MASTER-SECRET"}))
	if config != "" {
		writeConfigFile(t, dir, config)
	}
	_, done := startWait(t, t.Context(), dir, "\x1b", "", args...)
	res := finish(t, done)
	require.That(t, res.err == nil, res.err)
	return res.out
}

func writeConfigFile(t *testing.T, dir, data string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, proto.DaemonConfigFile), []byte(data), 0o600))
}

// Bad flags or URLs are refused before a window opens, with no fallback.
func TestPairWaitRefusedBeforeOpening(t *testing.T) {
	f := &fakeControl{state: proto.PairIdle}
	dir := pairFixture(t, f)
	check := func(args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()
		err := runPairWait(ctx, append([]string{"--state-dir", dir}, args...), nil, io.Discard, io.Discard)
		if err == nil {
			t.Errorf("%v accepted", args)
		}
		if err != nil && strings.Contains(err.Error(), "secret-pass") {
			t.Errorf("%v leaked credentials in error: %v", args, err)
		}
		f.mu.Lock()
		opened := f.state != proto.PairIdle
		f.mu.Unlock()
		require.Thatf(t, !opened, "%v opened a window", args)
	}
	for _, args := range [][]string{
		{"--public-url", "wss://mogu.example/ws"},
		{"--web-url", "https://web.example/"},
		{"--allow-private-http"},
		{"--url", ""},
		{"--url", "   "},
		{"--url", "ws://8.8.8.8/ws"},
		{"--url", "ws://172.32.0.1/ws"},
		{"--url", "ws://devbox/ws"},
		{"--url", "ws://10.0.0.2/ws?pin=1"},
		{"--url", "ws://u:secret-pass@10.0.0.2/ws"},
		{"--url", "ws://10.0.0.2/ws#pin=1"},
		{"--url", "http://8.8.8.8/"},
		{"--url", "http://devbox/"},
		{"--url", "http://10.20.30.40:8765/app"},
		{"--url", "http://10.20.30.40:8765/ws"},
		{"--url", "https://mogu.example/app"},
		{"--url", "https://mogu.example/app/"},
		{"--url", "https://mogu.example//"},
		{"--url", "https://u:secret-pass@mogu.example/"},
		{"--url", "https://mogu.example/?x=1"},
		{"--url", "https://mogu.example/#pin=1"},
		{"--url", "ftp://mogu.example/"},
	} {
		check(args...)
	}
}

func TestShareURLs(t *testing.T) {
	type want struct {
		daemon string
		web    string
		kind   shareKind
	}
	for raw, w := range map[string]want{
		"wss://h":                     {"wss://h/ws", "", shareTLS},
		"WSS://Mogu.Example:8443/":    {"wss://mogu.example:8443/ws", "", shareTLS},
		"wss://mogu.example/proxy/ws": {"wss://mogu.example/proxy/ws", "", shareTLS},
		"ws://127.0.0.1:8765/ws":      {"ws://127.0.0.1:8765/ws", "", shareLoopback},
		"ws://[::1]:1/x/ws":           {"ws://[::1]:1/x/ws", "", shareLoopback},
		"ws://localhost:1":            {"ws://localhost:1/ws", "", shareLoopback},
		"ws://10.147.83.2/ws":         {"ws://10.147.83.2/ws", "", sharePrivate},
		"ws://172.16.0.1:9000/x/ws":   {"ws://172.16.0.1:9000/x/ws", "", sharePrivate},
		"ws://192.168.1.2:1":          {"ws://192.168.1.2:1/ws", "", sharePrivate},
		"https://web.example":         {"wss://web.example/ws", "https://web.example/", shareTLS},
		"HTTPS://Mogu.Example:8443/":  {"wss://mogu.example:8443/ws", "https://mogu.example:8443/", shareTLS},
		"https://[2001:db8::1]:8443/": {"wss://[2001:db8::1]:8443/ws", "https://[2001:db8::1]:8443/", shareTLS},
		"http://127.0.0.1:5173/":      {"ws://127.0.0.1:5173/ws", "http://127.0.0.1:5173/", shareLoopback},
		"http://[::1]:8765":           {"ws://[::1]:8765/ws", "http://[::1]:8765/", shareLoopback},
		"http://localhost:8765":       {"ws://localhost:8765/ws", "http://localhost:8765/", shareLoopback},
		"http://10.20.30.40:8765/":    {"ws://10.20.30.40:8765/ws", "http://10.20.30.40:8765/", sharePrivate},
		"http://172.16.0.1:9000":      {"ws://172.16.0.1:9000/ws", "http://172.16.0.1:9000/", sharePrivate},
		"http://192.168.31.141:8888":  {"ws://192.168.31.141:8888/ws", "http://192.168.31.141:8888/", sharePrivate},
	} {
		daemon, web, kind, err := parsePairURL(raw)
		if err != nil || daemon != w.daemon || web != w.web || kind != w.kind {
			t.Errorf("parsePairURL(%q) = (%q, %q, %v, %v); want (%q, %q, %v, nil)", raw, daemon, web, kind, err, w.daemon, w.web, w.kind)
		}
	}
	for _, raw := range []string{
		"", " ", "ws://172.32.0.1/ws", "ws://100.64.0.1/ws", "ws://[fd00::1]/ws",
		"ws://[::ffff:10.0.0.1]/ws", "ws://010.0.0.1/ws", "ws://devbox/ws",
		"ws://evil.localhost/ws", "ws://0.0.0.0:8765/ws", "ws://10.0.0.1:0/ws",
		"ws://10.0.0.1:65536/ws", "wss://h/ws%0A",
		"http://10.0.0.1/#x", "http://u:p@10.0.0.1/", "http://172.32.0.1/",
		"http://100.64.0.1/", "http://[fd00::1]/", "http://0.0.0.0:8765/",
		"http://evil.localhost:8765/", "http://10.0.0.1/app", "http://10.0.0.1/ws",
		"https://web.example/app", "https://web.example/app/", "https://web.example/ws",
		"https://web.example//", "10.20.30.40:8765",
	} {
		if _, _, _, err := parsePairURL(raw); err == nil {
			t.Errorf("parsePairURL(%q) accepted", raw)
		}
	}
}

func TestPairWaitRejectsUnsafeURLs(t *testing.T) {
	for _, u := range []string{
		"ws://12.12.123.32:1234/ws", "ws://devbox/ws", "wss://h/ws?pin=1",
		"wss://u:p@h/ws", "wss://h/ws#pin=1", "http://h/ws", "wss://h:0/ws",
		"wss://h/%2e/ws", "http://web.example/", "https://web.example/?x=1",
		"https://web.example/#a", "ftp://web.example/",
	} {
		if _, _, _, err := parsePairURL(u); err == nil {
			t.Errorf("URL %q accepted", u)
		}
	}
	// No daemon on the socket: refused, nothing waits.
	dir, _ := os.MkdirTemp("", "mpw")
	defer os.RemoveAll(dir)
	endpoint.Write(dir, proto.Endpoint{PID: 1, URL: "ws://127.0.0.1:1/ws"})
	if err := runPairWait(t.Context(), []string{"--state-dir", dir}, nil, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "private socket") {
		t.Fatal(err)
	}
	// "mogud --pair" dispatches here instead of starting a daemon.
	if err := run(t.Context(), []string{"--pair", "--state-dir", dir}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "private socket") {
		t.Fatal(err)
	}
}

func TestPairWaitURLOverride(t *testing.T) {
	t.Run("http root derives same-origin ws and short web link", func(t *testing.T) {
		out := pairShare(t, []string{"ws://127.0.0.1:8765/ws"}, "", "--url", "http://10.20.30.40:8765/")
		wantWeb := "http://10.20.30.40:8765/#pin=" + testPairInvite
		wantNative := "ws://10.20.30.40:8765/ws#pin=" + testPairInvite
		var qr strings.Builder
		require.NoError(t, writeQR(&qr, wantWeb, false))
		for _, want := range []string{"Link: " + wantNative, "WebUI: " + wantWeb, qr.String(), "trusted private network", "camera app"} {
			require.Thatf(t, strings.Contains(out, want), "output lacks %q:\n%s", want, out)
		}
		require.Thatf(t, !strings.Contains(out, "#daemon=") && !strings.Contains(out, "loopback"), "unexpected:\n%s", out)
	})

	t.Run("https root derives wss and short web link", func(t *testing.T) {
		out := pairShare(t, []string{"ws://127.0.0.1:8765/ws"}, "", "--url", "HTTPS://Mogu.Example:8443")
		wantWeb := "https://mogu.example:8443/#pin=" + testPairInvite
		wantNative := "wss://mogu.example:8443/ws#pin=" + testPairInvite
		var qr strings.Builder
		require.NoError(t, writeQR(&qr, wantWeb, false))
		for _, want := range []string{"Link: " + wantNative, "WebUI: " + wantWeb, qr.String()} {
			require.Thatf(t, strings.Contains(out, want), "output lacks %q:\n%s", want, out)
		}
		require.Thatf(t, !strings.Contains(out, "trusted private network") && !strings.Contains(out, "loopback") && !strings.Contains(out, "camera app"), "unexpected note:\n%s", out)
	})

	t.Run("wss with reverse proxy path shares native link only", func(t *testing.T) {
		out := pairShareWeb(t, true, []string{"ws://192.168.1.2:8765/ws"}, "", "--url", "wss://proxy.example/mogu/ws")
		wantNative := "wss://proxy.example/mogu/ws#pin=" + testPairInvite
		var qr strings.Builder
		require.NoError(t, writeQR(&qr, wantNative, false))
		for _, want := range []string{"Link: " + wantNative, qr.String()} {
			require.Thatf(t, strings.Contains(out, want), "output lacks %q:\n%s", want, out)
		}
		require.Thatf(t, !strings.Contains(out, "WebUI:") && !strings.Contains(out, "https://proxy.example"), "unexpected WebUI:\n%s", out)
	})

	t.Run("terminal link matches QR for http root and wss override", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			rawURL  string
			wantURL string
		}{
			{"http root", "http://10.20.30.40:8765/", "http://10.20.30.40:8765/#pin=" + testPairInvite},
			{"wss proxy path", "wss://proxy.example/mogu/ws", "wss://proxy.example/mogu/ws#pin=" + testPairInvite},
		} {
			t.Run(tc.name, func(t *testing.T) {
				master, tty, err := pty.Open()
				require.NoError(t, err)
				defer master.Close()
				defer tty.Close()
				f := &fakeControl{state: proto.PairIdle}
				dir := pairFixture(t, f)
				done := make(chan error, 1)
				go func() {
					done <- runPairWait(t.Context(), []string{"--state-dir", dir, "--url", tc.rawURL}, tty, tty, io.Discard)
				}()
				var output strings.Builder
				readUntil := func(marker string) {
					t.Helper()
					for !strings.Contains(output.String(), marker) {
						b, err := fileKeys(master).wait(3 * time.Second)
						require.NoError(t, err)
						require.Thatf(t, len(b) > 0, "missing %q", marker)
						output.Write(b)
					}
				}
				readUntil("Esc to cancel")
				_, err = master.WriteString("\x1b")
				require.NoError(t, err)
				readUntil("Pairing cancelled")
				require.NoError(t, <-done)
				out := strings.ReplaceAll(output.String(), "\r\n", "\n")
				var qr strings.Builder
				require.NoError(t, writeQR(&qr, tc.wantURL, true))
				require.Thatf(t, strings.Count(out, "#pin=") == 1, "terminal should show only the QR link:\n%s", out)
				require.Thatf(t, strings.Contains(out, "Link: "+tc.wantURL+"\n") && strings.Contains(out, qr.String()), "terminal link/QR mismatch:\n%s", out)
				require.Thatf(t, !strings.Contains(out, "WebUI:"), "unexpected WebUI line in terminal:\n%s", out)
			})
		}
	})

	t.Run("ignores legacy publicUrl and webUrl in mogud.json and does not persist --url", func(t *testing.T) {
		f := &fakeControl{state: proto.PairIdle}
		dir := pairFixture(t, f)
		require.NoError(t, endpoint.Write(dir, proto.Endpoint{PID: 1, URL: "ws://127.0.0.1:8765/ws", URLs: []string{"ws://127.0.0.1:8765/ws", "ws://192.168.31.141:8765/ws"}, Web: true, Token: "MASTER-SECRET"}))
		const legacyConf = `{"publicUrl":"wss://old.example/ws","webUrl":"https://old-web.example/"}`
		writeConfigFile(t, dir, legacyConf)
		_, done := startWait(t, t.Context(), dir, "\x1b", "", "--url", "http://10.20.30.40:8765/")
		res := finish(t, done)
		require.NoError(t, res.err)
		require.That(t, strings.Contains(res.out, "WebUI: http://10.20.30.40:8765/#pin="+testPairInvite), res.out)
		gotConf, err := os.ReadFile(filepath.Join(dir, proto.DaemonConfigFile))
		require.NoError(t, err)
		require.That(t, string(gotConf) == legacyConf, "mogud.json modified")

		_, done = startWait(t, t.Context(), dir, "\x1b", "")
		res = finish(t, done)
		require.NoError(t, res.err)
		require.Thatf(t, strings.Contains(res.out, "Link: ws://192.168.31.141:8765/ws#pin="+testPairInvite) && strings.Contains(res.out, "WebUI: http://192.168.31.141:8765/#pin="+testPairInvite), "did not fall back to listener default:\n%s", res.out)
		require.Thatf(t, !strings.Contains(res.out, "old.example") && !strings.Contains(res.out, "10.20.30.40"), "leaked old config or previous --url:\n%s", res.out)
	})
}
