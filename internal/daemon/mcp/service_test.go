package mcp_test

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/mcp"
)

const (
	initRPC    = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	callRPC    = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"test","arguments":{},"_meta":{"progressToken":"ready"}}}`
	modernMeta = `"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"test","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}`
)

type client struct {
	s         *mcp.Service
	token, id string
}

func listen(t *testing.T, tool ...mcp.Tool) *mcp.Service {
	t.Helper()
	s, err := mcp.Listen(tool...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func issue(t *testing.T, s *mcp.Service, session string) client {
	t.Helper()
	token, err := s.Issue(session)
	if err != nil {
		t.Fatal(err)
	}
	return client{s: s, token: token}
}

func (c client) request(t *testing.T, body string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "POST", c.s.URL(), strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.id != "" {
		req.Header.Set("Mcp-Session-Id", c.id)
		req.Header.Set("Mcp-Protocol-Version", "2025-06-18")
	}
	return req
}

func (c client) modern(t *testing.T, method string) *http.Request {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":{` + modernMeta + `}}}`
	if method == "tools/call" {
		body = strings.Replace(callRPC, `"ready"`, `"ready",`+modernMeta, 1)
	}
	r := c.request(t, body)
	r.Header.Set("Mcp-Method", method)
	r.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	if method == "tools/call" {
		r.Header.Set("Mcp-Name", "test")
	}
	return r
}

func send(t *testing.T, req *http.Request, code int) *http.Response {
	t.Helper()
	// A broken DELETE must fail before the client could tear down the POST.
	timeout := 30 * time.Second
	if req.Method == "DELETE" {
		timeout = 10 * time.Second
	}
	res, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != code {
		t.Fatalf("%s: got HTTP %d, want %d", req.Method, res.StatusCode, code)
	}
	return res
}

func contains(t *testing.T, res *http.Response, want string) {
	t.Helper()
	body, err := io.ReadAll(res.Body)
	if err != nil || !strings.Contains(string(body), want) {
		t.Fatalf("want %s, got %s, err=%v", want, body, err)
	}
}

func (c *client) initialize(t *testing.T) {
	t.Helper()
	res := send(t, c.request(t, initRPC), 200)
	contains(t, res, `"protocolVersion":"2025-06-18"`)
	c.id = res.Header.Get("Mcp-Session-Id")
	if c.id == "" {
		t.Fatal("missing protocol session")
	}
	send(t, c.request(t, `{"jsonrpc":"2.0","method":"notifications/initialized"}`), 202)
}

func TestLoopbackAuth(t *testing.T) {
	s := listen(t)
	c := issue(t, s, "opaque")
	if !strings.HasPrefix(s.URL(), "http://127.0.0.1:") || !strings.HasSuffix(s.URL(), "/mcp") {
		t.Fatal("expected loopback endpoint")
	}
	for _, auth := range []string{"", "Bearer wrong", "Basic " + c.token} {
		r := c.request(t, initRPC)
		if auth == "" {
			r.Header.Del("Authorization")
		} else {
			r.Header.Set("Authorization", auth)
		}
		send(t, r, 401)
	}
	r := c.request(t, initRPC)
	r.Header.Add("Authorization", "Bearer second")
	send(t, r, 401)
	r = c.request(t, initRPC)
	r.Host = "127.0.0.1:1"
	send(t, r, 403)
	for _, origin := range []string{"", "https://example.org"} {
		r = c.request(t, initRPC)
		r.Header.Set("Origin", origin)
		send(t, r, 403)
	}
	if len(c.token) < 32 {
		t.Fatal("short credential")
	}
	for _, session := range []string{"", "opaque"} {
		if _, err := s.Issue(session); err == nil {
			t.Fatal("accepted empty/duplicate session")
		}
	}
	send(t, c.request(t, strings.Repeat(" ", 1<<20+1)), 413)
}

func TestGrantSpecificTools(t *testing.T) {
	s := listen(t)
	tool := mcp.NewTool("test", "Test", nil, func(string) mcp.Handler[struct{}] {
		return func(context.Context, mcp.Call, struct{}) (mcp.Result, error) {
			return mcp.Result{Text: "grant only"}, nil
		}
	})
	token, err := s.Issue("parent", tool)
	if err != nil {
		t.Fatal(err)
	}
	parent := client{s: s, token: token}
	child := issue(t, s, "child")
	parent.initialize(t)
	child.initialize(t)
	contains(t, send(t, parent.request(t, callRPC), 200), "grant only")
	contains(t, send(t, child.request(t, callRPC), 200), `"error":`)
	s.Revoke("parent")
	send(t, parent.request(t, callRPC), 401)
}

func TestIssueWhileRevoking(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	binds := 0
	s := listen(t, mcp.NewTool("test", "Test", nil, func(string) mcp.Handler[struct{}] {
		binds++
		if binds == 1 {
			close(started)
			select {
			case <-release:
			case <-time.After(5 * time.Second):
				t.Error("Revoke blocked on host binding")
			}
		}
		return nil
	}))
	done := make(chan error, 1)
	go func() {
		_, err := s.Issue("alpha")
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("Issue returned without binding: %v", err)
	}
	s.Revoke("alpha")
	close(release)
	if err := <-done; err == nil {
		t.Error("published a credential after revocation during binding")
		s.Revoke("alpha")
	}
	fresh := issue(t, s, "alpha")
	if _, err := s.Issue("alpha"); err == nil {
		t.Fatal("accepted duplicate session")
	}
	fresh.initialize(t)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Issue("beta"); err == nil {
		t.Fatal("issued after close")
	}
	if binds != 2 {
		t.Errorf("duplicate/closed issue called bind: %d bindings, want 2", binds)
	}
}

func TestProtocolSessions(t *testing.T) {
	tool := mcp.NewTool("test", "Who", nil, func(string) mcp.Handler[struct{}] {
		return func(_ context.Context, c mcp.Call, _ struct{}) (mcp.Result, error) {
			return mcp.Result{Text: c.Session}, nil
		}
	})
	s := listen(t, tool)
	a, b := issue(t, s, "alpha"), issue(t, s, "beta")
	a.initialize(t)
	b.id = a.id
	send(t, b.request(t, callRPC), 404)
	contains(t, send(t, a.request(t, callRPC), 200), `"text":"alpha"`)
	s.Revoke("alpha")
	s.Revoke("alpha")
	fresh := issue(t, s, "alpha")
	send(t, a.request(t, callRPC), 401)
	fresh.id = a.id
	send(t, fresh.request(t, callRPC), 404)
	b.id = ""
	res := send(t, b.modern(t, "server/discover"), 200)
	if res.Header.Get("Mcp-Session-Id") != "" {
		t.Fatal("unexpected protocol session")
	}
	contains(t, res, `"supportedVersions":`)
	contains(t, send(t, b.modern(t, "tools/call"), 200), `"text":"beta"`)
}

func TestCancelTool(t *testing.T) {
	for _, action := range []string{"notification", "disconnect", "modern disconnect", "delete", "invalid delete", "revoke", "close"} {
		t.Run(action, func(t *testing.T) {
			done := make(chan struct{})
			answer := make(chan struct{})
			tool := mcp.NewTool("test", "Wait", nil, func(string) mcp.Handler[struct{}] {
				return func(ctx context.Context, c mcp.Call, _ struct{}) (mcp.Result, error) {
					if err := c.Progress(1, "waiting"); err != nil {
						return mcp.Result{}, err
					}
					select {
					case <-answer:
						return mcp.Result{Text: "answer"}, nil
					case <-ctx.Done():
						close(done)
					case <-t.Context().Done():
					}
					return mcp.Result{}, ctx.Err()
				}
			})
			s := listen(t, tool)
			c := issue(t, s, "alpha")
			var r *http.Request
			if action == "modern disconnect" {
				r = c.modern(t, "tools/call")
			} else {
				c.initialize(t)
				r = c.request(t, callRPC)
			}
			res := send(t, r, 200)
			lines := bufio.NewScanner(res.Body)
			for lines.Scan() && !strings.Contains(lines.Text(), "notifications/progress") {
			}
			if !strings.Contains(lines.Text(), "notifications/progress") {
				t.Fatalf("missing ready event: %v", lines.Err())
			}
			select {
			case <-done:
				t.Fatal("tool cancelled before trigger")
			default:
			}
			switch action {
			case "notification":
				send(t, c.request(t, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":2}}`), 202)
			case "disconnect", "modern disconnect":
				res.Body.Close()
			case "delete", "invalid delete":
				req := c.request(t, "")
				req.Method = "DELETE"
				if action == "invalid delete" {
					req.Header.Set("Mcp-Protocol-Version", "2024-11-05")
					send(t, req, 400)
					close(answer)
					contains(t, res, `"text":"answer"`)
					return
				}
				send(t, req, 204)
			case "revoke":
				s.Revoke("alpha")
			case "close":
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				if _, err := s.Issue("beta"); err == nil {
					t.Fatal("issued after close")
				}
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("tool not cancelled")
			}
		})
	}
}
