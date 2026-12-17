package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestCheckURL(t *testing.T) {
	for _, u := range []string{
		"https://api.example.com/hooks/1:a/post", "https://example.com:8443/x?q=1", "https://8.8.8.8/x", "https://[2606:4700::1111]/",
		"https://hook.example./p",
	} {
		if err := CheckURL(u); err != nil {
			t.Fatalf("rejected %q", u)
		}
	}
	for _, u := range []string{
		"", "/relative", "http://example.com/", "ftp://example.com/", "https:opaque", "https://", "HTTPS://example.com/#x",
		"https://user:pw@example.com/", "https://example.com/#frag", "https://example.com/#", "https://localhost/", "https://a.localhost./",
		"https://LOCALHOST:443/", "https://example.com:0/", "https://example.com:99999/",
		"https://127.0.0.1/", "https://10.1.2.3/", "https://172.16.0.1/", "https://192.168.1.1/", "https://169.254.169.254/latest",
		"https://100.64.0.1/", "https://0.0.0.0/", "https://224.0.0.1/", "https://255.255.255.255/", "https://192.0.2.1/",
		"https://[::1]/", "https://[fe80::1%25eth0]/", "https://[fc00::1]/", "https://[::ffff:127.0.0.1]/", "https://[::]/", "https://[2001:db8::1]/",
		"https://example.com/" + strings.Repeat("a", MaxURL),
	} {
		if CheckURL(u) == nil {
			t.Fatalf("accepted %q", u)
		}
	}
	var d *Dispatcher
	if d.Post("https://example.com/", []byte(`{}`)) {
		t.Fatal("nil dispatcher accepted a request")
	}
	d.Wait()
}

// The default transport bypasses environment proxies and checks the IP it
// actually dials, so a name that resolves to the host is refused too.
func TestDefaultTransportBlocksNonPublicDials(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	tr := newTransport()
	if tr.Proxy != nil {
		t.Fatal("environment proxy honored")
	}
	for _, addr := range []string{"127.0.0.1:" + port, "localhost:" + port} {
		c, err := tr.DialContext(t.Context(), "tcp", addr)
		if err == nil {
			c.Close()
			t.Fatalf("dialed %s", addr)
		}
		if !errors.Is(err, errBlocked) {
			t.Fatalf("%s: %v", addr, err)
		}
	}

	// Through a dispatcher the refusal is logged without the URL.
	c := &capture{}
	ctx, cancel := context.WithCancel(t.Context())
	d := New(ctx, nil)
	d.logf = c.logf
	defer func() { cancel(); d.Wait() }()
	d.client.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return tr.DialContext(ctx, network, "localhost:"+port) // stands in for a rebound DNS answer
	}
	if !d.Post("https://rebind.example.com/hook?k=hidden-value", []byte(`{}`)) {
		t.Fatal("POST not queued")
	}
	log := waitLog(c)
	if !strings.Contains(log, "destination not allowed") || strings.Contains(log, "hidden") || strings.Contains(log, "rebind") {
		t.Fatal(log)
	}
}

func waitLog(c *capture) string {
	deadline := time.Now().Add(5 * time.Second)
	for c.text() == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	return c.text()
}

func TestClip(t *testing.T) {
	if Clip("short") != "short" {
		t.Fatal("changed short text")
	}
	s := strings.Repeat("界", MaxField)
	c := Clip(s)
	if len(c) > MaxField || !utf8.ValidString(c) || !strings.HasSuffix(c, "…") {
		t.Fatal(len(c))
	}
	if Clip("a\xffb") != "a\uFFFDb" {
		t.Fatal("invalid UTF-8 kept")
	}
}

func TestEncodeOversizedOptionsPreservesInput(t *testing.T) {
	text := strings.Repeat("界", MaxField)
	q := Question{Question: text, Options: make([]string, 2200), MultiSelect: true}
	for i := range q.Options {
		q.Options[i] = text[:600]
	}
	e := Event{Questions: []Question{q}}
	data, err := encode(e)
	var got Event
	if err != nil || len(data) > MaxBody || json.Unmarshal(data, &got) != nil || len(got.Questions) != 1 {
		t.Fatal("missing question", err)
	}
	out := got.Questions[0]
	if !out.MultiSelect || out.Question != clip(text, 128) || len(out.Options) != 0 {
		t.Fatal("wrong fallback question")
	}
	if e.Questions[0].Question != text || len(e.Questions[0].Options) != 2200 || e.Questions[0].Options[0] != text[:600] {
		t.Fatal("caller options mutated")
	}
}

func TestEncodeBounds(t *testing.T) {
	big := strings.Repeat("x", 200<<10)
	e := Event{Event: "input.required", Turn: &Turn{Input: big, Output: big}, Approval: &Approval{Description: big}, Error: &Error{Message: big}}
	for range 400 {
		e.Questions = append(e.Questions, Question{Question: big[:4<<10], Options: []string{big[:2<<10], "b"}})
	}
	b, err := encode(e)
	if err != nil || len(b) > MaxBody {
		t.Fatal(len(b), err)
	}
	var got Event
	if err := json.Unmarshal(b, &got); err != nil || got.Turn == nil || len(got.Questions) == 0 || got.Event != "input.required" {
		t.Fatal(err, got.Event)
	}
	if len(e.Turn.Input) != len(big) {
		t.Fatal("caller event mutated")
	}
}

type capture struct {
	mu   sync.Mutex
	logs []string
}

func (c *capture) logf(f string, a ...any) {
	c.mu.Lock()
	c.logs = append(c.logs, fmt.Sprintf(f, a...))
	c.mu.Unlock()
}

func (c *capture) text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.logs, "\n")
}

// dispatcher borrows a transport that sends every https://*.example.com
// request to the local TLS server, so no request leaves the machine.
func dispatcher(t *testing.T, srv *httptest.Server, c *capture) (*Dispatcher, context.CancelFunc) {
	t.Helper()
	tr := srv.Client().Transport.(*http.Transport).Clone()
	addr := srv.Listener.Addr().String()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := New(ctx, tr)
	d.logf = c.logf
	t.Cleanup(func() { cancel(); d.Wait(); tr.CloseIdleConnections() })
	return d, cancel
}

func TestDeliveryPayloadAndHeaders(t *testing.T) {
	type hit struct {
		path string
		hdr  http.Header
		body []byte
	}
	got := make(chan hit, 2)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.Host != "example.com" {
			t.Error(r.Method, r.Host)
		}
		got <- hit{r.URL.RequestURI(), r.Header, b}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c := &capture{}
	d, _ := dispatcher(t, srv, c)
	before := time.Now().UnixMilli()
	body, err := Payload(Event{Event: "turn.completed", Backend: "pi", Session: Session{LogicalID: "L", Title: "T", Project: "p", CWD: "/w"},
		Model: &Model{Provider: "openai", ID: "m", Thinking: "high"}, Turn: &Turn{Input: "in", Output: "out", DurationMs: 5}}, "host-a")
	if err != nil || !d.Post("https://example.com/one?a=1", body) {
		t.Fatal("payload not queued", err)
	}
	h := <-got
	if h.path != "/one?a=1" || h.hdr.Get("Content-Type") != "application/json" || h.hdr.Get("Authorization") != "" {
		t.Fatal(h.path, h.hdr)
	}
	var m map[string]any
	if err := json.Unmarshal(h.body, &m); err != nil {
		t.Fatal(err)
	}
	if m["version"] != 1.0 || m["event"] != "turn.completed" || len(m["id"].(string)) != 32 || m["timestamp"].(float64) < float64(before) ||
		m["source"].(map[string]any)["name"] != "host-a" || m["session"].(map[string]any)["logicalId"] != "L" || m["turn"].(map[string]any)["durationMs"] != 5.0 {
		t.Fatal(string(h.body))
	}
	for _, k := range []string{"questions", "approval", "error"} {
		if _, ok := m[k]; ok {
			t.Fatal("unexpected", k)
		}
	}
	// Each request carries its own URL; IDs are fresh per payload.
	body, err = Payload(Event{Event: "turn.completed"}, "host-a")
	if err != nil || !d.Post("https://example.com/two", body) {
		t.Fatal("second payload not queued", err)
	}
	h2 := <-got
	var m2 map[string]any
	json.Unmarshal(h2.body, &m2)
	if h2.path != "/two" || m2["id"] == m["id"] {
		t.Fatal("wrong URL or duplicate id", h2.path)
	}
	if c.text() != "" {
		t.Fatal(c.text())
	}
}

func TestFailuresAreLoggedSafely(t *testing.T) {
	var mu sync.Mutex
	paths := []string{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/target", http.StatusTemporaryRedirect)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	for _, path := range []string{"/redirect?k=hidden-value", "/fail?k=hidden-value"} {
		c := &capture{}
		d, _ := dispatcher(t, srv, c)
		if !d.Post("https://example.com"+path, []byte(`{"message":"body-secret"}`)) {
			t.Fatal("POST not queued")
		}
		log := waitLog(c)
		if !strings.Contains(log, "HTTP status") || strings.Contains(log, "hidden") || strings.Contains(log, "secret") || strings.Contains(log, "example.com") {
			t.Fatal(log)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, p := range paths {
		if p == "/target" {
			t.Fatal("redirect followed")
		}
	}
	if len(paths) != 2 {
		t.Fatal("retried or missing request", paths)
	}

	// Connection failures do not leak the URL either.
	dead := httptest.NewTLSServer(http.NotFoundHandler())
	dead.Close()
	c := &capture{}
	d, _ := dispatcher(t, dead, c)
	if !d.Post("https://example.com/x?k=hidden-value", []byte(`{"event":"turn.failed"}`)) {
		t.Fatal("POST not queued")
	}
	if log := waitLog(c); !strings.Contains(log, "request failed") || strings.Contains(log, "hidden") || strings.Contains(log, "127.0.0.1") || strings.Contains(log, "example.com") {
		t.Fatal(log)
	}
}

// A test transport is only borrowed: requests go through it and Wait does
// not close its connections.
type fakeTransport struct {
	reqs   chan *http.Request
	closed chan struct{}
}

func (f *fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f.reqs <- r
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
}

func (f *fakeTransport) CloseIdleConnections() { close(f.closed) }

func TestBorrowedTransport(t *testing.T) {
	ft := &fakeTransport{reqs: make(chan *http.Request, 2), closed: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	d := New(ctx, ft)
	urls := []string{"https://a.example.com/hook", "https://b.example.net:8443/x?y=1"}
	for _, u := range urls {
		if !d.Post(u, []byte(`{"text":"hi"}`)) {
			t.Fatal("POST not queued", u)
		}
	}
	// Invalid targets are refused up front, even with a borrowed transport.
	if d.Post("http://a.example.com/", []byte(`{}`)) || d.Post("https://127.0.0.1/", []byte(`{}`)) {
		t.Fatal("invalid URL queued")
	}
	seen := map[string]bool{}
	for range urls {
		select {
		case r := <-ft.reqs:
			if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
				t.Fatal(r.Method, r.Header)
			}
			seen[r.URL.String()] = true
		case <-time.After(3 * time.Second):
			t.Fatal("request did not use the given transport")
		}
	}
	for _, u := range urls {
		if !seen[u] {
			t.Fatal("missing", u, seen)
		}
	}
	cancel()
	d.Wait()
	select {
	case <-ft.closed:
		t.Fatal("borrowed transport was closed")
	default:
	}
}

func TestPostBoundsAndOwnsBody(t *testing.T) {
	d := &Dispatcher{ctx: t.Context(), queue: make(chan request, 1)}
	const u = "https://example.com/"
	body := []byte(`{"text":"` + strings.Repeat("x", MaxBody-len(`{"text":""}`)) + `"}`)
	if d.Post(u, []byte(`{`)) || d.Post(u, append(body, ' ')) || d.Post("https://localhost/", body) || !d.Post(u, body) {
		t.Fatal("invalid JSON, URL or body size check")
	}
	body[0] = '!'
	if queued := <-d.queue; len(queued.body) != MaxBody || queued.body[0] != '{' || queued.url != u {
		t.Fatal("queued body changed")
	}
}

func TestPostNeverBlocksAndBoundsConcurrency(t *testing.T) {
	release := make(chan struct{})
	var mu sync.Mutex
	active, peak := 0, 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		active++
		peak = max(peak, active)
		mu.Unlock()
		select {
		case <-release:
		case <-r.Context().Done():
		}
		mu.Lock()
		active--
		mu.Unlock()
	}))
	defer srv.Close()
	defer close(release)
	c := &capture{}
	d, cancel := dispatcher(t, srv, c)
	start := time.Now()
	accepted := 0
	for range queueSize + workers + 20 {
		if d.Post("https://example.com/", []byte(`{"event":"turn.completed"}`)) {
			accepted++
		}
	}
	if accepted < queueSize || accepted > queueSize+workers {
		t.Fatal("unexpected accepted count", accepted)
	}
	if time.Since(start) > time.Second {
		t.Fatal("Post blocked")
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	p := peak
	mu.Unlock()
	if p > workers {
		t.Fatal("concurrency", p)
	}
	if !strings.Contains(c.text(), "queue full") {
		t.Fatal("no drop reported")
	}
	cancel()
	done := make(chan struct{})
	go func() { d.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not return after cancel")
	}
	if d.Post("https://example.com/", []byte(`{}`)) {
		t.Fatal("request accepted after shutdown")
	}
}

func BenchmarkEncodeNotification(b *testing.B) {
	long := strings.Repeat("字", 12<<10)
	q := Question{Question: long, Options: []string{long, "short"}}
	many := make([]Question, 400)
	for i := range many {
		many[i] = q
	}
	options := make([]string, 8000)
	for i := range options {
		options[i] = long[:600]
	}
	for _, tc := range []struct {
		name  string
		event Event
	}{
		{"small", Event{Event: "turn.completed", Turn: &Turn{Input: "test", Output: "ok"}}},
		{"questions", Event{Event: "input.required", Questions: many}},
		{"options", Event{Event: "input.required", Questions: []Question{{Question: "choose", Options: options}}}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				out, err := encode(tc.event)
				if err != nil || len(out) > MaxBody {
					b.Fatal("invalid event", err)
				}
			}
		})
	}
}
