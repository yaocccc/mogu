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

// Plain ws:// and http:// on private addresses: different hosts and ports
// are fine; the output warns that nothing is encrypted.
func TestPairWaitPrivateHTTP(t *testing.T) {
	f := &fakeControl{state: proto.PairIdle}
	dir := pairFixture(t, f)
	in, done := startWait(t, t.Context(), dir, "--public-url", "ws://10.147.83.2:8765", "--web-url", "http://192.168.31.141:8888")
	waitFor(t, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.state == proto.PairOpen })
	in.WriteString("\x1b")
	res := finish(t, done)
	if res.err != nil {
		t.Fatal(res.err)
	}
	wantWeb := "http://192.168.31.141:8888/#daemon=" + url.QueryEscape("ws://10.147.83.2:8765/ws") + "&pin=0142746"
	for _, want := range []string{"Link: ws://10.147.83.2:8765/ws#pin=0142746", "WebUI: " + wantWeb, "does not encrypt", "camera app"} {
		if !strings.Contains(res.out, want) {
			t.Fatalf("output lacks %q:\n%s", want, res.out)
		}
	}
	if strings.Contains(res.out, "loopback") {
		t.Fatalf("loopback note for a private address:\n%s", res.out)
	}
}

// Without --public-url, the daemon's first private listen address is
// shared and the others are listed; mogud.json supplies defaults, and flags
// win over it.
func TestPairWaitDefaults(t *testing.T) {
	// share runs a waiter against a daemon listening on urls, with an
	// optional mogud.json, cancels it and returns the output.
	share := func(t *testing.T, urls []string, config string, args ...string) string {
		t.Helper()
		f := &fakeControl{state: proto.PairIdle}
		dir := pairFixture(t, f)
		if err := endpoint.Write(dir, proto.Endpoint{PID: 1, URL: "ws://127.0.0.1:8765/ws", URLs: urls, Token: "MASTER-SECRET"}); err != nil {
			t.Fatal(err)
		}
		if config != "" {
			writeConfigFile(t, dir, config)
		}
		in, done := startWait(t, t.Context(), dir, args...)
		waitFor(t, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.state == proto.PairOpen })
		in.WriteString("\x1b")
		res := finish(t, done)
		if res.err != nil {
			t.Fatal(res.err)
		}
		return res.out
	}

	out := share(t, []string{"ws://127.0.0.1:8765/ws", "ws://192.168.31.141:8765/ws", "ws://10.147.83.2:8765/ws"}, "")
	for _, want := range []string{"Link: ws://192.168.31.141:8765/ws#pin=", "Also reachable at: ws://10.147.83.2:8765/ws", "does not encrypt"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Also reachable at: ws://127.0.0.1") || strings.Contains(out, "camera app") || strings.Contains(out, "MASTER-SECRET") {
		t.Fatalf("unexpected:\n%s", out)
	}

	// Only loopback (an older record without urls): shared with the note.
	out = share(t, nil, "")
	if !strings.Contains(out, "Link: ws://127.0.0.1:8765/ws#pin=") || !strings.Contains(out, "loopback") {
		t.Fatalf("loopback:\n%s", out)
	}

	// mogud.json supplies both addresses.
	const conf = `{"publicUrl":"wss://mogu.example/ws","webUrl":"https://web.example/"}`
	out = share(t, []string{"ws://192.168.31.141:8765/ws"}, conf)
	if !strings.Contains(out, "Link: wss://mogu.example/ws#pin=") || !strings.Contains(out, "WebUI: https://web.example/#daemon=") || strings.Contains(out, "does not encrypt") {
		t.Fatalf("config:\n%s", out)
	}
	// Flags win over mogud.json.
	out = share(t, nil, conf, "--public-url", "ws://10.0.0.9:1/ws", "--web-url", "http://10.0.0.9:2/")
	if !strings.Contains(out, "Link: ws://10.0.0.9:1/ws#pin=") || !strings.Contains(out, "WebUI: http://10.0.0.9:2/#daemon=") {
		t.Fatalf("flags:\n%s", out)
	}
}

func writeConfigFile(t *testing.T, dir, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, proto.DaemonConfigFile), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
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
		if opened {
			t.Fatalf("%v %s opened a window", args, config)
		}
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
	// "mogud --pair" dispatches here instead of starting a daemon.
	if err := run(t.Context(), []string{"--pair", "--state-dir", dir}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "private socket") {
		t.Fatal(err)
	}
}
