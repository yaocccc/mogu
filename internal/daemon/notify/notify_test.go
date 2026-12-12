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

func TestValidate(t *testing.T) {
	ok := []Config{{}, {Webhook: &WebhookConfig{URL: "https://x.test/a?k=v", Headers: map[string]string{"Authorization": "Bearer s"}}}}
	for _, c := range ok {
		if err := c.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	bad := []*WebhookConfig{{}, {URL: "ftp://x.test"}, {URL: "/relative"}, {URL: "https://secret-host.test", Headers: map[string]string{"Bad Name": "x"}},
		{URL: "https://secret-host.test", Headers: map[string]string{"X-A": "secret\r\nX-B: y"}}, {URL: "https://secret-host.test", Headers: map[string]string{"host": "x"}}}
	for _, w := range bad {
		err := Config{Webhook: w}.Validate()
		if err == nil {
			t.Fatal("accepted", w)
		}
		if strings.Contains(err.Error(), "secret") {
			t.Fatal("error leaks configuration:", err)
		}
	}
	if New(context.Background(), Config{}, "h") != nil {
		t.Fatal("unconfigured dispatcher")
	}
	var d *Dispatcher
	d.Send(Event{Event: "turn.completed"})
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
	mu    sync.Mutex
	logs  []string
	calls chan *http.Request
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
	d := New(ctx, Config{Webhook: &WebhookConfig{URL: srv.URL + path, Headers: map[string]string{"Authorization": "Bearer top-secret", "X-Extra": "1"}}}, "host-a")
	d.logf = c.logf
	t.Cleanup(func() { cancel(); d.Wait() })
	return d, cancel
}

func TestDeliveryPayloadAndHeaders(t *testing.T) {
	got := make(chan []byte, 1)
	hdr := make(chan http.Header, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost {
			t.Error(r.Method)
		}
		hdr <- r.Header
		got <- b
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c := &capture{}
	d, _ := dispatcher(t, srv, "/hook", c)
	before := time.Now().UnixMilli()
	d.Send(Event{Event: "turn.completed", Backend: "pi", Session: Session{LogicalID: "L", Title: "T", Project: "p", CWD: "/w"},
		Model: &Model{Provider: "openai", ID: "m", Thinking: "high"}, Turn: &Turn{Input: "in", Output: "out", DurationMs: 5}})
	h, b := <-hdr, <-got
	if h.Get("Content-Type") != "application/json" || h.Get("Authorization") != "Bearer top-secret" || h.Get("X-Extra") != "1" {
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
	d.Send(Event{Event: "turn.completed"})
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
		d.Send(Event{Event: "turn.failed", Turn: &Turn{Input: "body-secret"}})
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
	d.Send(Event{Event: "turn.failed"})
	deadline := time.Now().Add(5 * time.Second)
	for c.text() == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if log := c.text(); !strings.Contains(log, "request failed") || strings.Contains(log, "secret") || strings.Contains(log, "127.0.0.1") {
		t.Fatal(log)
	}
}

func TestSendNeverBlocksAndBoundsConcurrency(t *testing.T) {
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
	for range queueSize + workers + 20 {
		d.Send(Event{Event: "turn.completed"})
	}
	if time.Since(start) > time.Second {
		t.Fatal("Send blocked")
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
	d.Send(Event{Event: "turn.completed"}) // after shutdown: discarded
}
