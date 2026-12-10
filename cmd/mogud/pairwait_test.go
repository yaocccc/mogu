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
)

// fakeControl is a stand-in for the daemon's private control socket.
type fakeControl struct {
	mu       sync.Mutex
	state    string
	window   string
	expires  int64
	check    string
	label    string
	approved []windowBody
	cancels  []windowBody
	noID     bool // behave like a daemon without window IDs
}

func (f *fakeControl) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var body windowBody
	if r.Method == http.MethodPost && r.ContentLength != 0 {
		json.NewDecoder(r.Body).Decode(&body)
	}
	id := f.window
	if f.noID {
		id = ""
	}
	switch r.URL.Path {
	case proto.PairingOpenPath:
		f.state, f.window, f.expires = proto.PairOpen, "w1", time.Now().Add(2*time.Minute).UnixMilli()
		if f.noID {
			id = ""
		} else {
			id = f.window
		}
		json.NewEncoder(w).Encode(windowOpened{proto.PairingOpened{Invite: "0142746", ExpiresAt: f.expires}, id})
	case proto.PairingStatusPath:
		s := windowStatus{proto.PairingStatus{State: f.state, ExpiresAt: f.expires}, id}
		if f.state == proto.PairPending {
			s.Label, s.Check = f.label, f.check
		}
		json.NewEncoder(w).Encode(s)
	case proto.PairingApprovePath:
		f.approved = append(f.approved, body)
		if body.Check != f.check {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"error":"check code does not match"}`)
			return
		}
		f.state = proto.PairIdle
		io.WriteString(w, `{}`)
	case proto.PairingCancelPath:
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
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	l, err := net.Listen("unix", filepath.Join(dir, proto.LocalSocketFile))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: f}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	if err = endpoint.Write(dir, proto.Endpoint{PID: 1, URL: "ws://127.0.0.1:8765/ws", Token: "MASTER-SECRET"}); err != nil {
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
	if err != nil {
		t.Fatal(err)
	}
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
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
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
	if res.err != nil {
		t.Fatal(res.err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.approved) != 1 || f.approved[0] != (windowBody{Check: "123456", WindowID: "w1"}) {
		t.Fatalf("approvals %+v", f.approved)
	}
	if len(f.cancels) != 0 {
		t.Fatalf("approved window cancelled: %+v", f.cancels)
	}
	for _, want := range []string{"PIN: 0142746", "Link: ws://127.0.0.1:8765/ws#pin=0142746", "Check code: 123456", "Device approved", "loopback"} {
		if !strings.Contains(res.out, want) {
			t.Fatalf("output lacks %q:\n%s", want, res.out)
		}
	}
	if strings.ContainsAny(res.out, "\x1b\u202e") || strings.Contains(res.out, "MASTER-SECRET") {
		t.Fatalf("unsafe output:\n%q", res.out)
	}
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
			if res.err != nil || !strings.Contains(res.out, "cancelled") {
				t.Fatalf("%v\n%s", res.err, res.out)
			}
			if len(f.cancels) != 1 || f.cancels[0].WindowID != "w1" || len(f.approved) != 0 {
				t.Fatalf("cancels %+v approvals %+v", f.cancels, f.approved)
			}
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
	if res.err == nil || !strings.Contains(res.err.Error(), "closed") {
		t.Fatal(res.err)
	}
	f.mu.Lock()
	if len(f.cancels) != 0 {
		t.Fatalf("cancelled a window that is not ours: %+v", f.cancels)
	}
	f.mu.Unlock()

	old := &fakeControl{state: proto.PairIdle, noID: true}
	dir = pairFixture(t, old)
	in, done := startWait(t, t.Context(), dir)
	waitFor(t, func() bool { old.mu.Lock(); defer old.mu.Unlock(); return old.state == proto.PairOpen })
	in.WriteString("\x1b")
	if res = finish(t, done); res.err != nil {
		t.Fatal(res.err)
	}
	old.mu.Lock()
	defer old.mu.Unlock()
	if len(old.cancels) != 1 {
		t.Fatalf("cancels %+v", old.cancels)
	}
}

func TestPairWaitWebLinkAndQR(t *testing.T) {
	f := &fakeControl{state: proto.PairIdle}
	dir := pairFixture(t, f)
	in, done := startWait(t, t.Context(), dir, "--public-url", "WSS://Mogu.Example:8443", "--web-url", "https://web.example/app")
	waitFor(t, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.state == proto.PairOpen })
	in.WriteString("\x1b")
	res := finish(t, done)
	if res.err != nil {
		t.Fatal(res.err)
	}
	wantWeb := "https://web.example/app#daemon=" + url.QueryEscape("wss://mogu.example:8443/ws") + "&pin=0142746"
	if !strings.Contains(res.out, "Link: wss://mogu.example:8443/ws#pin=0142746") || !strings.Contains(res.out, "WebUI: "+wantWeb) || strings.Contains(res.out, "loopback") {
		t.Fatalf("links:\n%s", res.out)
	}
	// The QR has its quiet zone: blank rows above the symbol.
	lines := strings.Split(res.out, "\n")
	start := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "WebUI: ") {
			start = i + 1
		}
	}
	if start < 0 || strings.TrimSpace(lines[start]) != "" || strings.TrimSpace(lines[start+1]) != "" || !strings.ContainsAny(lines[start+2], "█▀▄") {
		t.Fatalf("QR quiet zone missing:\n%s", strings.Join(lines[start:start+4], "\n"))
	}
}

func TestPairWaitPrivateHTTP(t *testing.T) {
	f := &fakeControl{state: proto.PairIdle}
	dir := pairFixture(t, f)
	in, done := startWait(t, t.Context(), dir, "--allow-private-http", "--public-url", "ws://10.147.83.2:8080", "--web-url", "http://10.147.83.2:8080")
	waitFor(t, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.state == proto.PairOpen })
	in.WriteString("\x1b")
	res := finish(t, done)
	if res.err != nil {
		t.Fatal(res.err)
	}
	wantWeb := "http://10.147.83.2:8080/#daemon=" + url.QueryEscape("ws://10.147.83.2:8080/ws") + "&pin=0142746"
	for _, want := range []string{"Link: ws://10.147.83.2:8080/ws#pin=0142746", "WebUI: " + wantWeb, "encrypted private network", "camera app"} {
		if !strings.Contains(res.out, want) {
			t.Fatalf("output lacks %q:\n%s", want, res.out)
		}
	}
}

func TestPairWaitPrivateHTTPRefusedBeforeOpening(t *testing.T) {
	f := &fakeControl{state: proto.PairIdle}
	dir := pairFixture(t, f)
	for _, args := range [][]string{
		{"--public-url", "ws://10.0.0.2:80/ws", "--web-url", "http://10.0.0.2/"}, // no opt-in
		{"--allow-private-http"},
		{"--allow-private-http", "--public-url", "ws://10.0.0.2/ws"},
		{"--allow-private-http", "--public-url", "ws://10.0.0.2:8080/ws", "--web-url", "http://10.0.0.3:8080/"},
		{"--allow-private-http", "--public-url", "ws://10.0.0.2:8080/ws", "--web-url", "http://10.0.0.2:8081/"},
		{"--allow-private-http", "--public-url", "ws://8.8.8.8/ws", "--web-url", "http://8.8.8.8/"},
		{"--allow-private-http", "--public-url", "wss://10.0.0.2/ws", "--web-url", "https://10.0.0.2/"},
		{"--allow-private-http", "--public-url", "ws://10.0.0.2/ws?pin=1", "--web-url", "http://10.0.0.2/"},
		{"--allow-private-http", "--public-url", "ws://u@10.0.0.2/ws", "--web-url", "http://10.0.0.2/"},
	} {
		err := runPairWait(t.Context(), append([]string{"--state-dir", dir}, args...), nil, io.Discard, io.Discard)
		if err == nil {
			t.Errorf("%v accepted", args)
		}
		f.mu.Lock()
		opened := f.state != proto.PairIdle
		f.mu.Unlock()
		if opened {
			t.Fatalf("%v opened a window", args)
		}
	}
}

func TestSharePrivateHTTP(t *testing.T) {
	for _, c := range [][2]string{
		{"ws://10.147.83.2/ws", "http://10.147.83.2:80/"}, // default port is 80 on both
		{"ws://172.16.0.1:9000/x/ws", "http://172.16.0.1:9000/app"},
		{"ws://192.168.1.2:1", "http://192.168.1.2:1"},
	} {
		if _, _, err := sharePrivateHTTP(c[0], c[1]); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
	for _, c := range [][2]string{
		{"ws://172.32.0.1/ws", "http://172.32.0.1/"},      // outside 172.16/12
		{"ws://127.0.0.1/ws", "http://127.0.0.1/"},        // loopback is not private here
		{"ws://100.64.0.1/ws", "http://100.64.0.1/"},      // CGNAT
		{"ws://[fd00::1]/ws", "http://[fd00::1]/"},        // IPv6
		{"ws://[::ffff:10.0.0.1]/ws", "http://10.0.0.1/"}, // mapped
		{"ws://010.0.0.1/ws", "http://010.0.0.1/"},
		{"ws://devbox/ws", "http://devbox/"},
		{"ws://10.0.0.1:0/ws", "http://10.0.0.1:0/"},
		{"ws://10.0.0.1:65536/ws", "http://10.0.0.1:65536/"},
		{"ws://10.0.0.1/ws", "http://10.0.0.1/#x"},
		{"ws://10.0.0.1/ws", "http://u:p@10.0.0.1/"},
		{"ws://10.0.0.1/ws", ""},
	} {
		if _, _, err := sharePrivateHTTP(c[0], c[1]); err == nil {
			t.Errorf("%v accepted", c)
		}
	}
}

func TestPairWaitRejectsUnsafeURLs(t *testing.T) {
	for _, u := range []string{"ws://12.12.123.32:1234/ws", "ws://devbox/ws", "wss://h/ws?pin=1", "wss://u:p@h/ws", "wss://h/ws#pin=1", "http://h/ws", "wss://h:0/ws", "wss://h/%2e/ws"} {
		if _, _, err := shareDaemonURL(u); err == nil {
			t.Errorf("daemon URL %q accepted", u)
		}
	}
	for u, loop := range map[string]bool{"wss://h": false, "ws://127.0.0.1:8765/ws": true, "ws://[::1]:1/x/ws": true, "ws://localhost:1": true} {
		if _, got, err := shareDaemonURL(u); err != nil || got != loop {
			t.Errorf("daemon URL %q: %v %v", u, got, err)
		}
	}
	for _, u := range []string{"http://web.example/", "https://web.example/?x=1", "https://web.example/#a", "ftp://web.example/"} {
		if _, err := shareWebURL(u); err == nil {
			t.Errorf("web URL %q accepted", u)
		}
	}
	for _, u := range []string{"https://web.example", "http://127.0.0.1:5173/"} {
		if _, err := shareWebURL(u); err != nil {
			t.Errorf("web URL %q: %v", u, err)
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
