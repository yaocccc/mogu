package notify

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/require"
)

func TestCheckURL(t *testing.T) {
	for _, u := range []string{
		"https://api.example.com/hooks/1:a/post", "https://example.com:8443/x?q=1", "https://8.8.8.8/x", "https://[2606:4700::1111]/",
		"https://hook.example./p", "https://1e100.net/", "https://0x7f.example.com/", "https://例え.jp/hook",
	} {
		require.Thatf(t, checkURL(u, false) == nil, "rejected %q", u)
	}
	for _, u := range []string{
		"", "/relative", "http://example.com/", "ftp://example.com/", "https:opaque", "https://", "HTTPS://example.com/#x",
		"https://user:pw@example.com/", "https://example.com/#frag", "https://example.com/#", "https://localhost/", "https://a.localhost./",
		"https://LOCALHOST:443/", "https://example.com:0/", "https://example.com:99999/",
		"https://127.0.0.1/", "https://10.1.2.3/", "https://172.16.0.1/", "https://192.168.1.1/", "https://169.254.169.254/latest",
		"https://100.64.0.1/", "https://0.0.0.0/", "https://224.0.0.1/", "https://255.255.255.255/", "https://192.0.2.1/",
		"https://[::1]/", "https://[fe80::1%25eth0]/", "https://[fc00::1]/", "https://[::ffff:127.0.0.1]/", "https://[::]/", "https://[2001:db8::1]/",
		"https://example.com/" + strings.Repeat("a", MaxURL),
		// Spellings that some resolvers, and so some proxies, read as an IPv4 address.
		"https://127.1/", "https://2130706433/", "https://0x7f000001/", "https://0X7F.0.0.1/", "https://017700000001/", "https://0x/",
		"https://127.0.0.1../", "https://localhost../", "https://example.123/",
	} {
		require.Thatf(t, checkURL(u, false) != nil, "accepted %q", u)
	}
	var d *Dispatcher
	require.That(t, !d.Post("https://example.com/", []byte(`{}`)), "nil dispatcher accepted a request")
	d.Wait()
}

// The default transport bypasses environment proxies and checks the IP it
// actually dials, so a name that resolves to the host is refused too.
func TestDefaultTransportBlocksNonPublicDials(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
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
	tr := newTransport(nil)
	require.That(t, tr.Proxy == nil, "environment proxy honored")
	for _, addr := range []string{"127.0.0.1:" + port, "localhost:" + port} {
		c, err := tr.DialContext(t.Context(), "tcp", addr)
		if err == nil {
			c.Close()
			t.Fatalf("dialed %s", addr)
		}
		require.Thatf(t, errors.Is(err, errBlocked), "%s: %v", addr, err)
	}

	// Through a dispatcher the refusal is logged without the URL.
	c := &capture{}
	ctx, cancel := context.WithCancel(t.Context())
	d := New(ctx, nil, nil)
	d.logf = c.logf
	defer func() { cancel(); d.Wait() }()
	d.client.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return tr.DialContext(ctx, network, "localhost:"+port) // stands in for a rebound DNS answer
	}
	require.That(t, d.Post("https://rebind.example.com/hook?k=hidden-value", []byte(`{}`)), "POST not queued")
	log := waitLog(c)
	require.That(t, strings.Contains(log, "destination not allowed") && !strings.Contains(log, "hidden") && !strings.Contains(log, "rebind"), log)
}

// refusingProxy is a loopback forward proxy that reports the first line of
// each request and refuses to open the tunnel.
func refusingProxy(t *testing.T) (*url.URL, <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	lines := make(chan string, 8)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			lines <- strings.TrimSpace(line)
			io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
			c.Close()
		}
	}()
	return &url.URL{Scheme: "http", Host: ln.Addr().String()}, lines
}

// With the host's explicit proxy, mogud dials only the proxy, which may be on
// loopback, and leaves resolving and reaching the destination to it. The URL
// rules and the log hygiene of a direct request still hold.
func TestExplicitProxyCarriesRequests(t *testing.T) {
	// Environment settings must neither replace the proxy nor bypass it.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("NO_PROXY", "*")
	proxy, lines := refusingProxy(t)
	tr := newTransport(proxy)
	require.That(t, tr.Proxy != nil, "the configured proxy is not installed")
	via, err := tr.Proxy(&http.Request{URL: &url.URL{Scheme: "https", Host: "example.com"}})
	require.That(t, err == nil && via != nil && via.String() == proxy.String(), "requests do not use the configured proxy", via, err)

	c := &capture{}
	ctx, cancel := context.WithCancel(t.Context())
	d := New(ctx, nil, proxy)
	d.logf = c.logf
	defer func() { cancel(); d.Wait() }()
	// Nothing here checks the dialed IP, so a host that only becomes localhost
	// or an IP literal once the HTTP client maps it to ASCII is refused too.
	for _, u := range []string{"http://example.com/", "https://localhost/", "https://127.0.0.1/", "https://10.1.2.3/", "https://[::1]/",
		"https://127.1/", "https://127。0。0。1/", "https://１２７.0.0.1/", "https://ｌｏｃａｌｈｏｓｔ/", "https://%EF%BC%91%EF%BC%92%EF%BC%97.0.0.1/"} {
		require.Thatf(t, !d.Post(u, []byte(`{}`)), "queued %q", u)
	}
	// The reserved .invalid name never resolves here: it has to reach the
	// proxy as a name.
	require.That(t, d.Post("https://hook.invalid:8443/p?k=hidden-value", []byte(`{}`)), "POST not queued")
	select {
	case line := <-lines:
		require.That(t, line == "CONNECT hook.invalid:8443 HTTP/1.1", line)
	case <-time.After(5 * time.Second):
		t.Fatalf("the proxy received no request; log: %q", c.text())
	}
	log := waitLog(c)
	require.That(t, strings.Contains(log, "request failed") && !strings.Contains(log, "hidden") && !strings.Contains(log, "hook") &&
		!strings.Contains(log, proxy.Port()), log)
}

// An HTTPS proxy that also offers HTTP/2 must still get a CONNECT it can
// read: Go writes CONNECT as HTTP/1.1 whatever the proxy's TLS negotiated.
func TestHTTPSProxyGetsHTTP1Connect(t *testing.T) {
	seen := make(chan string, 1)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case seen <- r.Method + " " + r.Host + " " + r.Proto:
		default:
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	proxy, err := ParseProxy("https://" + srv.Listener.Addr().String())
	require.NoError(t, err)
	c := &capture{}
	ctx, cancel := context.WithCancel(t.Context())
	d := New(ctx, nil, proxy)
	d.logf = c.logf
	defer func() { cancel(); d.Wait() }()
	// Trust the test proxy's certificate, keeping what New configured.
	tr := d.client.Transport.(*http.Transport)
	if tr.TLSClientConfig == nil {
		tr.TLSClientConfig = &tls.Config{}
	}
	tr.TLSClientConfig.RootCAs = srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	require.That(t, d.Post("https://hook.invalid:8443/p", []byte(`{}`)), "POST not queued")
	log := waitLog(c) // the proxy refuses the tunnel, so the request fails either way
	select {
	case got := <-seen:
		require.That(t, got == "CONNECT hook.invalid:8443 HTTP/1.1", got)
	default:
		t.Fatalf("the proxy read no CONNECT; log: %q", log)
	}
}

// A proxy that accepts the connection and then says nothing must not keep it
// after the request timed out: the HTTP client dials apart from the request
// and gives a SOCKS handshake no deadline, and each destination has only
// two connections.
func TestTimedOutRequestReleasesProxyConnection(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	released := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			released <- err
			return
		}
		defer conn.Close()
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, err = io.Copy(io.Discard, conn) // ends when mogud closes its side
		released <- err
	}()
	c := &capture{}
	ctx, cancel := context.WithCancel(t.Context())
	d := New(ctx, nil, &url.URL{Scheme: "socks5", Host: ln.Addr().String()})
	d.logf = c.logf
	d.client.Timeout = 100 * time.Millisecond
	defer func() { cancel(); d.Wait() }()
	require.That(t, d.Post("https://hook.invalid/p", []byte(`{}`)), "POST not queued")
	log := waitLog(c)
	require.That(t, strings.Contains(log, "request timed out"), log)
	err = <-released
	require.That(t, !errors.Is(err, os.ErrDeadlineExceeded), "the connection to the silent proxy stayed open", err)
}

func TestParseProxy(t *testing.T) {
	for raw, want := range map[string]string{
		"http://127.0.0.1:7890": "http://127.0.0.1:7890", "HTTP://proxy.lan:3128/": "http://proxy.lan:3128",
		"https://proxy.example.com:8443": "https://proxy.example.com:8443",
		"socks5://10.0.0.2:1080":         "socks5://10.0.0.2:1080", "socks5h://[::1]:1080": "socks5h://[::1]:1080",
	} {
		u, err := ParseProxy(raw)
		require.Thatf(t, err == nil && u != nil && u.String() == want, "%q: %v, %v", raw, u, err)
	}
	u, err := ParseProxy("")
	require.That(t, u == nil && err == nil, "empty value is not 'no proxy'", u, err)
	for _, raw := range []string{
		"127.0.0.1:7890", "//127.0.0.1:7890", "ftp://127.0.0.1:7890", "socks4://127.0.0.1:1080", "http:127.0.0.1:7890",
		"http://127.0.0.1", "http://:7890", "http://127.0.0.1:0", "http://127.0.0.1:99999", "http://127.0.0.1:port",
		"http://user:secret-pw@127.0.0.1:7890", "http://user@127.0.0.1:7890", "http://127.0.0.1:7890/secret-pw",
		"http://127.0.0.1:7890?k=secret-pw", "http://127.0.0.1:7890?", "http://127.0.0.1:7890#secret-pw", "http://127.0.0.1:7890#",
		" http://127.0.0.1:7890", "http://127.0.0.1:7890\n", "http://proxy]:7890", "http://[::1:7890", "http://::1:7890",
	} {
		u, err := ParseProxy(raw)
		require.Thatf(t, err != nil && u == nil, "accepted %q as %v", raw, u)
		require.Thatf(t, !strings.Contains(err.Error(), "secret-pw") && !strings.Contains(err.Error(), "127.0.0.1"), "error quotes the value: %v", err)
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
	require.That(t, Clip("short") == "short", "changed short text")
	s := strings.Repeat("界", MaxField)
	c := Clip(s)
	require.That(t, len(c) <= MaxField && utf8.ValidString(c) && strings.HasSuffix(c, "…"), len(c))
	require.That(t, Clip("a\xffb") == "a\uFFFDb", "invalid UTF-8 kept")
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
	require.That(t, err == nil && len(data) <= MaxBody && json.Unmarshal(data, &got) == nil && len(got.Questions) == 1, "missing question", err)
	out := got.Questions[0]
	require.That(t, out.MultiSelect && out.Question == clip(text, 128) && len(out.Options) == 0, "wrong fallback question")
	require.That(t, e.Questions[0].Question == text && len(e.Questions[0].Options) == 2200 && e.Questions[0].Options[0] == text[:600], "caller options mutated")
}

func TestEncodeBounds(t *testing.T) {
	big := strings.Repeat("x", 200<<10)
	e := Event{Event: "input.required", Turn: &Turn{Input: big, Output: big}, Approval: &Approval{Description: big}, Error: &Error{Message: big}}
	for range 400 {
		e.Questions = append(e.Questions, Question{Question: big[:4<<10], Options: []string{big[:2<<10], "b"}})
	}
	b, err := encode(e)
	require.That(t, err == nil && len(b) <= MaxBody, len(b), err)
	var got Event
	err = json.Unmarshal(b, &got)
	require.That(t, err == nil && got.Turn != nil && len(got.Questions) != 0 && got.Event == "input.required", err, got.Event)
	require.That(t, len(e.Turn.Input) == len(big), "caller event mutated")

	// Invalid UTF-8 runs that shrink when replaced with U+FFFD must still encode validly within MaxBody.
	bad := strings.Repeat("\xff", 4000)
	badEvent := Event{Event: "input.required", Questions: []Question{
		{Question: bad, Options: []string{bad, "a\xffb"}},
		{Question: strings.Repeat("界", 500) + "\xff" + "tail", Options: []string{strings.Repeat("x", 600)}},
	}}
	b2, err := encode(badEvent)
	require.That(t, err == nil && len(b2) <= MaxBody && utf8.Valid(b2), len(b2), err)
	var got2 Event
	require.NoError(t, json.Unmarshal(b2, &got2))
	require.That(t, len(got2.Questions) == 2 && got2.Questions[0].Question == "\uFFFD" && got2.Questions[0].Options[1] == "a\uFFFDb", got2.Questions)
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
	d := New(ctx, tr, nil)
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
	require.That(t, err == nil && d.Post("https://example.com/one?a=1", body), "payload not queued", err)
	h := <-got
	require.That(t, h.path == "/one?a=1" && h.hdr.Get("Content-Type") == "application/json" && h.hdr.Get("Authorization") == "", h.path, h.hdr)
	var m map[string]any
	require.NoError(t, json.Unmarshal(h.body, &m))
	require.That(t, m["version"] == 1.0 && m["event"] == "turn.completed" && len(m["id"].(string)) == 32 && !(m["timestamp"].(float64) < float64(before)) && m["source"].(map[string]any)["name"] == "host-a" && m["session"].(map[string]any)["logicalId"] == "L" && m["turn"].(map[string]any)["durationMs"] == 5.0, string(h.body))
	for _, k := range []string{"questions", "approval", "error"} {
		_, ok := m[k]
		require.That(t, !ok, "unexpected", k)
	}
	// Each request carries its own URL; IDs are fresh per payload.
	body, err = Payload(Event{Event: "turn.completed"}, "host-a")
	require.That(t, err == nil && d.Post("https://example.com/two", body), "second payload not queued", err)
	h2 := <-got
	var m2 map[string]any
	json.Unmarshal(h2.body, &m2)
	require.That(t, h2.path == "/two" && m2["id"] != m["id"], "wrong URL or duplicate id", h2.path)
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
		require.That(t, d.Post("https://example.com"+path, []byte(`{"message":"body-secret"}`)), "POST not queued")
		log := waitLog(c)
		require.That(t, strings.Contains(log, "HTTP status") && !strings.Contains(log, "hidden") && !strings.Contains(log, "secret") && !strings.Contains(log, "example.com"), log)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, p := range paths {
		require.That(t, p != "/target", "redirect followed")
	}
	require.That(t, len(paths) == 2, "retried or missing request", paths)

	// Connection failures do not leak the URL either.
	dead := httptest.NewTLSServer(http.NotFoundHandler())
	dead.Close()
	c := &capture{}
	d, _ := dispatcher(t, dead, c)
	require.That(t, d.Post("https://example.com/x?k=hidden-value", []byte(`{"event":"turn.failed"}`)), "POST not queued")
	log := waitLog(c)
	require.That(t, strings.Contains(log, "request failed") && !strings.Contains(log, "hidden") && !strings.Contains(log, "127.0.0.1") && !strings.Contains(log, "example.com"), log)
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
	d := New(ctx, ft, nil)
	urls := []string{"https://a.example.com/hook", "https://b.example.net:8443/x?y=1"}
	for _, u := range urls {
		require.That(t, d.Post(u, []byte(`{"text":"hi"}`)), "POST not queued", u)
	}
	// Invalid targets are refused up front, even with a borrowed transport.
	require.That(t, !d.Post("http://a.example.com/", []byte(`{}`)) && !d.Post("https://127.0.0.1/", []byte(`{}`)), "invalid URL queued")
	seen := map[string]bool{}
	for range urls {
		select {
		case r := <-ft.reqs:
			require.That(t, r.Method == http.MethodPost && r.Header.Get("Content-Type") == "application/json", r.Method, r.Header)
			seen[r.URL.String()] = true
		case <-time.After(3 * time.Second):
			t.Fatal("request did not use the given transport")
		}
	}
	for _, u := range urls {
		require.That(t, seen[u], "missing", u, seen)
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
	require.That(t, !d.Post(u, []byte(`{`)) && !d.Post(u, append(body, ' ')) && !d.Post("https://localhost/", body) && d.Post(u, body), "invalid JSON, URL or body size check")
	body[0] = '!'
	queued := <-d.queue
	require.That(t, len(queued.body) == MaxBody && queued.body[0] == '{' && queued.url == u, "queued body changed")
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
	require.That(t, accepted >= queueSize && accepted <= queueSize+workers, "unexpected accepted count", accepted)
	require.That(t, time.Since(start) <= time.Second, "Post blocked")
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	p := peak
	mu.Unlock()
	require.That(t, p <= workers, "concurrency", p)
	require.That(t, strings.Contains(c.text(), "queue full"), "no drop reported")
	cancel()
	done := make(chan struct{})
	go func() { d.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not return after cancel")
	}
	require.That(t, !d.Post("https://example.com/", []byte(`{}`)), "request accepted after shutdown")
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
				require.That(b, err == nil && len(out) <= MaxBody, "invalid event", err)
			}
		})
	}
}
