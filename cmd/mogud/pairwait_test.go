//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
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

// fakeControl is a stand-in for the daemon's private control socket.
type fakeControl struct {
	mu       sync.Mutex
	state    string
	window   string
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
		if f.noID {
			json.NewEncoder(w).Encode(map[string]any{"invite": "0142746", "expiresAt": f.expires})
		} else {
			json.NewEncoder(w).Encode(proto.PairingOpened{Invite: "0142746", ExpiresAt: f.expires, WindowID: f.window})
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
			require.That(t, strings.Count(output.String(), "#pin=") == 1, "terminal should show only the QR link")
			for _, want := range []string{"Link: http://127.0.0.1:8765/#pin=0142746", "Check code: 123456", "both devices", "y approve", "n reject"} {
				require.Thatf(t, strings.Contains(output.String(), want), "missing %q", want)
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
	for _, want := range []string{"PIN: 0142746", "Link: ws://127.0.0.1:8765/ws#pin=0142746", "Check code: 123456", "Device approved", "loopback"} {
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
	const link = "http://192.168.1.2:8765/#pin=0142746"
	var qr strings.Builder
	require.NoError(t, writeQR(&qr, link, false))
	for _, want := range []string{"Link: " + lan + "#pin=0142746", "WebUI: " + link, "Also reachable at: " + listeners[2], qr.String(), "Expires in:", "trusted private network", "camera app"} {
		require.That(t, strings.Contains(out, want), "missing direct Web link, QR or safety note")
	}
	for _, bad := range []string{"#daemon=", "loopback", "[l]"} {
		require.Thatf(t, !strings.Contains(out, bad), "unexpected %q", bad)
	}
	out = pairShareWeb(t, true, []string{local}, "")
	require.That(t, strings.Contains(out, "Link: "+local+"#pin=0142746") && strings.Contains(out, "WebUI: http://127.0.0.1:8765/#pin=0142746") && strings.Contains(out, "loopback"), "missing loopback warning or link")
	out = pairShareWeb(t, true, listeners, `{"publicUrl":"wss://proxy.example/ws"}`)
	require.That(t, strings.Contains(out, "Link: wss://proxy.example/ws#pin=0142746") && !strings.Contains(out, "https://proxy.example"), "public URL does not imply a Web UI")
	out = pairShareWeb(t, true, listeners, "", "--web-url", "http://192.168.1.3:9000")
	require.That(t, strings.Contains(out, "Link: "+lan+"#pin=0142746") && strings.Contains(out, "WebUI: http://192.168.1.3:9000/#daemon="+url.QueryEscape(lan)+"&pin=0142746"), "explicit Web UI ignored")
}

func TestPairWaitWebLinkAndQR(t *testing.T) {
	out := pairShare(t, nil, "", "--public-url", "WSS://Mogu.Example:8443", "--web-url", "https://web.example/app")
	wantWeb := "https://web.example/app#daemon=" + url.QueryEscape("wss://mogu.example:8443/ws") + "&pin=0142746"
	require.Thatf(t, strings.Contains(out, "Link: wss://mogu.example:8443/ws#pin=0142746") && strings.Contains(out, "WebUI: "+wantWeb) && !strings.Contains(out, "loopback"), "links:\n%s", out)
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

// Plain ws:// and http:// on private addresses: different hosts and ports
// are fine; the output warns that nothing is encrypted.
func TestPairWaitPrivateHTTP(t *testing.T) {
	out := pairShare(t, nil, "", "--public-url", "ws://10.147.83.2:8765", "--web-url", "http://192.168.31.141:8888")
	wantWeb := "http://192.168.31.141:8888/#daemon=" + url.QueryEscape("ws://10.147.83.2:8765/ws") + "&pin=0142746"
	for _, want := range []string{"Link: ws://10.147.83.2:8765/ws#pin=0142746", "WebUI: " + wantWeb, "trusted private network", "camera app"} {
		require.Thatf(t, strings.Contains(out, want), "output lacks %q:\n%s", want, out)
	}
	require.Thatf(t, !strings.Contains(out, "loopback"), "loopback note for a private address:\n%s", out)
}

// Without --public-url, the daemon's first private listen address is
// shared and the others are listed; mogud.json supplies defaults, and flags
// win over it.
func TestPairWaitDefaults(t *testing.T) {
	out := pairShare(t, []string{"ws://127.0.0.1:8765/ws", "ws://192.168.31.141:8765/ws", "ws://10.147.83.2:8765/ws"}, "")
	for _, want := range []string{"Link: ws://192.168.31.141:8765/ws#pin=", "Also reachable at: ws://10.147.83.2:8765/ws", "trusted private network"} {
		require.Thatf(t, strings.Contains(out, want), "output lacks %q:\n%s", want, out)
	}
	require.Thatf(t, !strings.Contains(out, "Also reachable at: ws://127.0.0.1") && !strings.Contains(out, "camera app") && !strings.Contains(out, "MASTER-SECRET"), "unexpected:\n%s", out)

	// Only loopback: shared with the note.
	out = pairShare(t, []string{"ws://127.0.0.1:8765/ws"}, "")
	require.Thatf(t, strings.Contains(out, "Link: ws://127.0.0.1:8765/ws#pin=") && strings.Contains(out, "loopback"), "loopback:\n%s", out)

	// mogud.json supplies both addresses.
	const conf = `{"publicUrl":"wss://mogu.example/ws","webUrl":"https://web.example/"}`
	out = pairShare(t, []string{"ws://192.168.31.141:8765/ws"}, conf)
	require.Thatf(t, strings.Contains(out, "Link: wss://mogu.example/ws#pin=") && strings.Contains(out, "WebUI: https://web.example/#daemon=") && !strings.Contains(out, "trusted private network"), "config:\n%s", out)
	// Flags win over mogud.json.
	out = pairShare(t, nil, conf, "--public-url", "ws://10.0.0.9:1/ws", "--web-url", "http://10.0.0.9:2/")
	require.Thatf(t, strings.Contains(out, "Link: ws://10.0.0.9:1/ws#pin=") && strings.Contains(out, "WebUI: http://10.0.0.9:2/#daemon="), "flags:\n%s", out)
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

// Bad addresses, from flags or mogud.json, are refused before a window opens.
func TestPairWaitRefusedBeforeOpening(t *testing.T) {
	f := &fakeControl{state: proto.PairIdle}
	dir := pairFixture(t, f)
	check := func(args []string, config string) {
		t.Helper()
		os.Remove(filepath.Join(dir, proto.DaemonConfigFile))
		if config != "" {
			writeConfigFile(t, dir, config)
		}
		err := runPairWait(t.Context(), append([]string{"--state-dir", dir}, args...), nil, io.Discard, io.Discard)
		if err == nil {
			t.Errorf("%v %s accepted", args, config)
		}
		f.mu.Lock()
		opened := f.state != proto.PairIdle
		f.mu.Unlock()
		require.Thatf(t, !opened, "%v %s opened a window", args, config)
	}
	for _, args := range [][]string{
		{"--public-url", "ws://8.8.8.8/ws"},
		{"--public-url", "ws://172.32.0.1/ws"},
		{"--public-url", "ws://devbox/ws"},
		{"--public-url", "ws://10.0.0.2/ws?pin=1"},
		{"--public-url", "ws://u@10.0.0.2/ws"},
		{"--web-url", "http://8.8.8.8/"},
		{"--web-url", "http://devbox/"},
		// An https page cannot open plain ws:// on another host.
		{"--public-url", "ws://10.0.0.2:8765/ws", "--web-url", "https://web.example/"},
		{"--allow-private-http"},
	} {
		check(args, "")
	}
	for _, config := range []string{
		`{"publicUrl":"ws://8.8.8.8/ws"}`,
		`{"webUrl":"http://8.8.8.8/"}`,
		`{"publicUrl":null}`,
		`{`,
	} {
		check(nil, config)
	}
	writeConfigFile(t, dir, `{"publicUrl":"ws://10.0.0.2/ws","unknown":1,"defaultBackend":"codex"}`)
	got, err := pairShareTargets(dir, "", "")
	require.That(t, err == nil && got.daemon == "ws://10.0.0.2/ws", got, err)
}

func TestShareURLs(t *testing.T) {
	for raw, want := range map[string]shareKind{
		"wss://h": shareTLS, "ws://127.0.0.1:8765/ws": shareLoopback, "ws://[::1]:1/x/ws": shareLoopback, "ws://localhost:1": shareLoopback,
		"ws://10.147.83.2/ws": sharePrivate, "ws://172.16.0.1:9000/x/ws": sharePrivate, "ws://192.168.1.2:1": sharePrivate,
	} {
		if _, got, err := shareDaemonURL(raw); err != nil || got != want {
			t.Errorf("daemon URL %q: %v %v", raw, got, err)
		}
	}
	for _, raw := range []string{"ws://172.32.0.1/ws", "ws://100.64.0.1/ws", "ws://[fd00::1]/ws", "ws://[::ffff:10.0.0.1]/ws", "ws://010.0.0.1/ws", "ws://devbox/ws", "ws://10.0.0.1:0/ws", "ws://10.0.0.1:65536/ws"} {
		if _, _, err := shareDaemonURL(raw); err == nil {
			t.Errorf("daemon URL %q accepted", raw)
		}
	}
	for raw, want := range map[string]shareKind{"https://web.example": shareTLS, "http://127.0.0.1:5173/": shareLoopback, "http://192.168.31.141:8888": sharePrivate} {
		if _, got, err := shareWebURL(raw); err != nil || got != want {
			t.Errorf("web URL %q: %v %v", raw, got, err)
		}
	}
	for _, raw := range []string{"http://10.0.0.1/#x", "http://u:p@10.0.0.1/", "http://172.32.0.1/", ""} {
		if _, _, err := shareWebURL(raw); err == nil {
			t.Errorf("web URL %q accepted", raw)
		}
	}
}

func TestPairWaitRejectsUnsafeURLs(t *testing.T) {
	for _, u := range []string{"ws://12.12.123.32:1234/ws", "ws://devbox/ws", "wss://h/ws?pin=1", "wss://u:p@h/ws", "wss://h/ws#pin=1", "http://h/ws", "wss://h:0/ws", "wss://h/%2e/ws"} {
		if _, _, err := shareDaemonURL(u); err == nil {
			t.Errorf("daemon URL %q accepted", u)
		}
	}
	for _, u := range []string{"http://web.example/", "https://web.example/?x=1", "https://web.example/#a", "ftp://web.example/"} {
		if _, _, err := shareWebURL(u); err == nil {
			t.Errorf("web URL %q accepted", u)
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
