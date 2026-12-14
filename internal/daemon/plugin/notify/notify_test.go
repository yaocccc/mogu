package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestNewRejectsInvalidTarget(t *testing.T) {
	for _, target := range []string{"", "ftp://x.test", "/relative", "https:opaque", "https://"} {
		if New(t.Context(), target, "h", nil) != nil {
			t.Fatalf("accepted %q", target)
		}
	}
	var d *Dispatcher
	if d.Post([]byte(`{}`)) {
		t.Fatal("nil dispatcher accepted a request")
	}
	d.Wait()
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

func dispatcher(t *testing.T, srv *httptest.Server, path string, c *capture) (*Dispatcher, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	d := New(ctx, srv.URL+path, "host-a", nil)
	d.logf = c.logf
	t.Cleanup(func() { cancel(); d.Wait() })
	return d, cancel
}

func TestDeliveryPayloadAndHeaders(t *testing.T) {
	got := make(chan []byte, 1)
	hdr := make(chan http.Header, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.Path != "/bot123:secret/sendMessage" {
			t.Error(r.Method, r.URL.Path)
		}
		hdr <- r.Header
		got <- b
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c := &capture{}
	d, _ := dispatcher(t, srv, "/bot123:secret/sendMessage", c)
	before := time.Now().UnixMilli()
	body, err := d.Payload(Event{Event: "turn.completed", Backend: "pi", Session: Session{LogicalID: "L", Title: "T", Project: "p", CWD: "/w"},
		Model: &Model{Provider: "openai", ID: "m", Thinking: "high"}, Turn: &Turn{Input: "in", Output: "out", DurationMs: 5}})
	if err != nil || !d.Post(body) {
		t.Fatal("payload not queued", err)
	}
	h, b := <-hdr, <-got
	if h.Get("Content-Type") != "application/json" || h.Get("Authorization") != "" {
		t.Fatal(h)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["version"] != 1.0 || m["event"] != "turn.completed" || len(m["id"].(string)) != 32 || m["timestamp"].(float64) < float64(before) ||
		m["source"].(map[string]any)["name"] != "host-a" || m["session"].(map[string]any)["logicalId"] != "L" || m["turn"].(map[string]any)["durationMs"] != 5.0 {
		t.Fatal(string(b))
	}
	for _, k := range []string{"questions", "approval", "error"} {
		if _, ok := m[k]; ok {
			t.Fatal("unexpected", k)
		}
	}
	body, err = d.Payload(Event{Event: "turn.completed"})
	if err != nil || !d.Post(body) {
		t.Fatal("second payload not queued", err)
	}
	b2 := <-got
	<-hdr
	var m2 map[string]any
	json.Unmarshal(b2, &m2)
	if m2["id"] == m["id"] {
		t.Fatal("duplicate id")
	}
	if c.text() != "" {
		t.Fatal(c.text())
	}
}

func TestFailuresAreLoggedSafely(t *testing.T) {
	var mu sync.Mutex
	paths := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	for _, path := range []string{"/redirect?token=url-secret", "/fail?token=url-secret"} {
		c := &capture{}
		d, _ := dispatcher(t, srv, path, c)
		if !d.Post([]byte(`{"message":"body-secret"}`)) {
			t.Fatal("POST not queued")
		}
		deadline := time.Now().Add(5 * time.Second)
		for c.text() == "" && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		log := c.text()
		if !strings.Contains(log, "HTTP status") || strings.Contains(log, "secret") || strings.Contains(log, srv.URL) {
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
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	c := &capture{}
	d, _ := dispatcher(t, dead, "/x?token=url-secret", c)
	if !d.Post([]byte(`{"event":"turn.failed"}`)) {
		t.Fatal("POST not queued")
	}
	deadline := time.Now().Add(5 * time.Second)
	for c.text() == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if log := c.text(); !strings.Contains(log, "request failed") || strings.Contains(log, "secret") || strings.Contains(log, "127.0.0.1") {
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
	ft := &fakeTransport{reqs: make(chan *http.Request, 1), closed: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	d := New(ctx, "https://api.telegram.org/bot123:fake/sendMessage", "h", ft)
	if !d.Post([]byte(`{"chat_id":"1","text":"hi"}`)) {
		t.Fatal("POST not queued")
	}
	select {
	case r := <-ft.reqs:
		if r.Method != http.MethodPost || r.URL.String() != "https://api.telegram.org/bot123:fake/sendMessage" || r.Header.Get("Content-Type") != "application/json" {
			t.Fatal(r.Method, r.Header)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("request did not use the given transport")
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
	d := &Dispatcher{ctx: t.Context(), queue: make(chan []byte, 1)}
	body := []byte(`{"text":"` + strings.Repeat("x", MaxBody-len(`{"text":""}`)) + `"}`)
	if d.Post([]byte(`{`)) || d.Post(append(body, ' ')) || !d.Post(body) {
		t.Fatal("invalid JSON or body size check")
	}
	body[0] = '!'
	if queued := <-d.queue; len(queued) != MaxBody || queued[0] != '{' {
		t.Fatal("queued body changed")
	}
}

func TestPostNeverBlocksAndBoundsConcurrency(t *testing.T) {
	release := make(chan struct{})
	var mu sync.Mutex
	active, peak := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	d, cancel := dispatcher(t, srv, "/", c)
	start := time.Now()
	accepted := 0
	for range queueSize + workers + 20 {
		if d.Post([]byte(`{"event":"turn.completed"}`)) {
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
	if d.Post([]byte(`{}`)) {
		t.Fatal("request accepted after shutdown")
	}
}
