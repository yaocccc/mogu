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

	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPairDispatch(t *testing.T) {
	var stderr bytes.Buffer
	err := run(t.Context(), []string{"pair", "--help"}, io.Discard, &stderr)
	require.Thatf(t, err == nil && strings.HasPrefix(stderr.String(), pairWaitUsage), "pair --help: %v %q", err, stderr.String())

	// Legacy --pair top-level flag is no longer accepted.
	err = run(t.Context(), []string{"--pair"}, io.Discard, io.Discard)
	require.That(t, err != nil, "--pair was still accepted")

	// Unknown subcommand is rejected cleanly.
	err = run(t.Context(), []string{"pair", "bogus"}, io.Discard, io.Discard)
	require.Thatf(t, err != nil && strings.Contains(err.Error(), "unknown pair command"), "bogus: %v", err)

	// --state-dir works both before and after a subcommand.
	f := &fakeControl{state: proto.PairIdle}
	dir := pairFixture(t, f)
	for _, args := range [][]string{{"pair", "status", "--state-dir", dir}, {"pair", "--state-dir", dir, "status"}} {
		var out bytes.Buffer
		require.NoError(t, run(t.Context(), args, &out, io.Discard))
		require.Thatf(t, strings.Contains(out.String(), "State: idle"), "%v: %q", args, out.String())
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
	noID     bool // behave like a daemon without window IDs
}

func (f *fakeControl) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case proto.PairingOpenPath:
		f.state, f.window, f.expires = proto.PairOpen, "w1", time.Now().Add(2*time.Minute).UnixMilli()
		if f.noID {
			json.NewEncoder(w).Encode(map[string]any{"invite": "0142746", "expiresAt": f.expires})
			return
		}
		json.NewEncoder(w).Encode(proto.PairingOpened{Invite: "0142746", ExpiresAt: f.expires, WindowID: f.window})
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

func (f *fakeControl) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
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
	old := pairStatusEvery
	pairStatusEvery = 10 * time.Millisecond
	t.Cleanup(func() { pairStatusEvery = old })
	return dir
}

type waitResult struct {
	out string
	err error
}

func startWait(t *testing.T, ctx context.Context, dir string, extra ...string) (*os.File, chan waitResult) {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { r.Close(); w.Close() })
	done := make(chan waitResult, 1)
	go func() {
		var out bytes.Buffer
		err := runPairWait(ctx, append([]string{"--state-dir", dir}, extra...), r, &out, io.Discard)
		done <- waitResult{out.String(), err}
	}()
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

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		require.That(t, !time.Now().After(deadline), "condition not reached")
	}
}

func TestPairWaitApprovesTypedCheck(t *testing.T) {
	f := &fakeControl{state: proto.PairIdle}
	dir := pairFixture(t, f)
	in, done := startWait(t, t.Context(), dir)
	waitFor(t, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.state == proto.PairOpen })
	// Digits typed before a request are ignored.
	in.WriteString("999")
	f.set(func() { f.state, f.check, f.label = proto.PairPending, "123456", "phone\x1b[2J\u202e" })
	time.Sleep(60 * time.Millisecond)
	in.WriteString("654321\r") // not the check: refused locally, nothing sent
	time.Sleep(30 * time.Millisecond)
	in.WriteString("12345")
	in.WriteString("6\r")
	res := finish(t, done)
	require.That(t, res.err == nil, res.err)
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Thatf(t, len(f.approved) == 1 && f.approved[0] == (proto.PairingApprove{Check: "123456", WindowID: "w1"}), "approvals %+v", f.approved)
	require.Thatf(t, len(f.cancels) == 0, "approved window cancelled: %+v", f.cancels)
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
			f := &fakeControl{state: proto.PairIdle}
			dir := pairFixture(t, f)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			in, done := startWait(t, ctx, dir)
			waitFor(t, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.state == proto.PairOpen })
			// An arrow key is not Esc.
			in.WriteString("\x1b[A")
			time.Sleep(30 * time.Millisecond)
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
	f := &fakeControl{state: proto.PairIdle}
	dir := pairFixture(t, f)
	_, done := startWait(t, t.Context(), dir)
	waitFor(t, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.state == proto.PairOpen })
	f.set(func() { f.window = "w2" })
	res := finish(t, done)
	require.That(t, res.err != nil && strings.Contains(res.err.Error(), "closed"), res.err)
	f.mu.Lock()
	require.Thatf(t, len(f.cancels) == 0, "cancelled a window that is not ours: %+v", f.cancels)
	f.mu.Unlock()

	old := &fakeControl{state: proto.PairIdle, noID: true}
	dir = pairFixture(t, old)
	in, done := startWait(t, t.Context(), dir)
	waitFor(t, func() bool { old.mu.Lock(); defer old.mu.Unlock(); return old.state == proto.PairOpen })
	in.WriteString("\x1b")
	res = finish(t, done)
	require.That(t, res.err == nil, res.err)
	old.mu.Lock()
	defer old.mu.Unlock()
	require.Thatf(t, len(old.cancels) == 1, "cancels %+v", old.cancels)
}

func TestPairWaitWebLinkAndQR(t *testing.T) {
	// Separate WebUI and daemon origins produce #daemon=...&pin=...
	out := pairShare(t, nil, nil, "", "--url", "WSS://Mogu.Example:8443", "--web-url", "https://web.example/app")
	wantLink := "https://web.example/app#daemon=" + url.QueryEscape("wss://mogu.example:8443/ws") + "&pin=0142746"
	require.Thatf(t, strings.Contains(out, "Address: wss://mogu.example:8443/ws") && strings.Contains(out, "WebUI: https://web.example/app") && strings.Contains(out, "Link: "+wantLink) && !strings.Contains(out, "loopback"), "links:\n%s", out)
	// The QR has its quiet zone: blank rows above the symbol.
	lines := strings.Split(out, "\n")
	start := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "Expires in: ") {
			start = i + 1
		}
	}
	require.Thatf(t, start >= 0 && strings.TrimSpace(lines[start]) == "" && strings.TrimSpace(lines[start+1]) == "" && strings.ContainsAny(lines[start+2], "█▀▄"), "QR quiet zone missing:\n%s", strings.Join(lines[start:start+4], "\n"))

	// Unified https:// --url produces compact same-origin #pin=...
	out = pairShare(t, nil, nil, "", "--url", "https://mogu.example/")
	require.Thatf(t, strings.Contains(out, "WebUI: https://mogu.example/") && strings.Contains(out, "Link: https://mogu.example/#pin=0142746") && !strings.Contains(out, "#daemon="), "unified:\n%s", out)
}

// Plain ws:// and http:// on private addresses: different hosts and ports
// are fine; the output warns that nothing is encrypted.
func TestPairWaitPrivateHTTP(t *testing.T) {
	out := pairShare(t, nil, nil, "", "--url", "ws://10.147.83.2:8765", "--web-url", "http://192.168.31.141:8888")
	wantLink := "http://192.168.31.141:8888/#daemon=" + url.QueryEscape("ws://10.147.83.2:8765/ws") + "&pin=0142746"
	for _, want := range []string{"Address: ws://10.147.83.2:8765/ws", "WebUI: http://192.168.31.141:8888/", "Link: " + wantLink, "trusted private network", "camera app"} {
		require.Thatf(t, strings.Contains(out, want), "output lacks %q:\n%s", want, out)
	}
	require.Thatf(t, !strings.Contains(out, "loopback"), "loopback note for a private address:\n%s", out)
}

// Without --url, the daemon's first private listen address is shared and
// hosted WebURLs are auto-detected for both same-port and dedicated-port modes.
func TestPairWaitDefaults(t *testing.T) {
	out := pairShare(t, []string{"ws://127.0.0.1:8765/ws", "ws://192.168.31.141:8765/ws", "ws://10.147.83.2:8765/ws"}, nil, "")
	for _, want := range []string{"Link: ws://192.168.31.141:8765/ws#pin=", "Also reachable at: ws://10.147.83.2:8765/ws", "trusted private network"} {
		require.Thatf(t, strings.Contains(out, want), "output lacks %q:\n%s", want, out)
	}
	require.Thatf(t, !strings.Contains(out, "Also reachable at: ws://127.0.0.1") && !strings.Contains(out, "camera app") && !strings.Contains(out, "MASTER-SECRET"), "unexpected:\n%s", out)

	// Same-port hosted WebUI: auto-detects compact http://.../#pin= link.
	out = pairShare(t, []string{"ws://127.0.0.1:8765/ws", "ws://192.168.31.141:8765/ws"}, []string{"http://127.0.0.1:8765/", "http://192.168.31.141:8765/"}, "")
	require.Thatf(t, strings.Contains(out, "WebUI: http://192.168.31.141:8765/") && strings.Contains(out, "Link: http://192.168.31.141:8765/#pin=0142746") && !strings.Contains(out, "#daemon="), "auto same-port:\n%s", out)

	// Dedicated-port hosted WebUI: auto-detects #daemon=...&pin=... link.
	out = pairShare(t, []string{"ws://192.168.31.141:8765/ws"}, []string{"http://192.168.31.141:8080/"}, "")
	wantDed := "http://192.168.31.141:8080/#daemon=" + url.QueryEscape("ws://192.168.31.141:8765/ws") + "&pin=0142746"
	require.Thatf(t, strings.Contains(out, "WebUI: http://192.168.31.141:8080/") && strings.Contains(out, "Link: "+wantDed), "auto dedicated:\n%s", out)

	// Only loopback: shared with the note.
	out = pairShare(t, []string{"ws://127.0.0.1:8765/ws"}, nil, "")
	require.Thatf(t, strings.Contains(out, "Link: ws://127.0.0.1:8765/ws#pin=") && strings.Contains(out, "loopback"), "loopback:\n%s", out)

	// mogud.json supplies both addresses.
	const conf = `{"publicUrl":"wss://mogu.example/ws","webUrl":"https://web.example/"}`
	out = pairShare(t, []string{"ws://192.168.31.141:8765/ws"}, nil, conf)
	require.Thatf(t, strings.Contains(out, "Address: wss://mogu.example/ws") && strings.Contains(out, "Link: https://web.example/#daemon=") && !strings.Contains(out, "trusted private network"), "config:\n%s", out)
	// Flags win over mogud.json.
	out = pairShare(t, nil, nil, conf, "--url", "ws://10.0.0.9:1/ws", "--web-url", "http://10.0.0.9:2/")
	require.Thatf(t, strings.Contains(out, "Address: ws://10.0.0.9:1/ws") && strings.Contains(out, "Link: http://10.0.0.9:2/#daemon="), "flags:\n%s", out)
}

// pairShare runs a waiter against a daemon listening on urls/webURLs, with an
// optional mogud.json, cancels it and returns the output.
func pairShare(t *testing.T, urls, webURLs []string, config string, args ...string) string {
	t.Helper()
	f := &fakeControl{state: proto.PairIdle}
	dir := pairFixture(t, f)
	require.NoError(t, endpoint.Write(dir, proto.Endpoint{PID: 1, URL: "ws://127.0.0.1:8765/ws", URLs: urls, WebURLs: webURLs, Token: "MASTER-SECRET"}))
	if config != "" {
		writeConfigFile(t, dir, config)
	}
	in, done := startWait(t, t.Context(), dir, args...)
	waitFor(t, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.state == proto.PairOpen })
	in.WriteString("\x1b")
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
		{"--url", "ws://8.8.8.8/ws"},
		{"--url", "ws://172.32.0.1/ws"},
		{"--url", "ws://devbox/ws"},
		{"--url", "ws://10.0.0.2/ws?pin=1"},
		{"--url", "ws://u@10.0.0.2/ws"},
		{"--url", "http://8.8.8.8/"},
		{"--web-url", "http://8.8.8.8/"},
		{"--web-url", "http://devbox/"},
		// An https page cannot open plain ws:// on another host.
		{"--url", "ws://10.0.0.2:8765/ws", "--web-url", "https://web.example/"},
		{"--allow-private-http"},
	} {
		check(args, "")
	}
	for _, config := range []string{
		`{"publicUrl":"ws://8.8.8.8/ws"}`,
		`{"webUrl":"http://8.8.8.8/"}`,
		`{"publicUrl":"ws://10.0.0.2/ws","unknown":1}`,
		`{`,
	} {
		check(nil, config)
	}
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
	// "mogud pair" dispatches to interactive pairing instead of starting a daemon.
	if err := run(t.Context(), []string{"pair", "--state-dir", dir}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "private socket") {
		t.Fatal(err)
	}
}
