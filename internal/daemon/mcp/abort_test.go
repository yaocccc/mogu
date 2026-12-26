package mcp

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCancelOnDisconnectRejectsUnauthenticated(t *testing.T) {
	t.Parallel()
	for name, extra := range map[string]*sdk.RequestExtra{
		"noExtra":    nil,
		"noToken":    {},
		"noRequest":  {TokenInfo: &auth.TokenInfo{}},
		"badRequest": {TokenInfo: &auth.TokenInfo{Extra: map[string]any{"request": "invalid"}}},
	} {
		t.Run(name, func(t *testing.T) {
			handler := cancelOnDisconnect(func(context.Context, string, sdk.Request) (sdk.Result, error) {
				t.Fatal("unauthenticated tool call reached next")
				return nil, nil
			})
			res, err := handler(t.Context(), "tools/call", &sdk.CallToolRequest{Extra: extra})
			if res != nil || err != auth.ErrInvalidToken {
				t.Fatalf("call = %+v, err = %v", res, err)
			}
		})
	}
}

func TestServeRejectsUnauthenticated(t *testing.T) {
	t.Parallel()
	s := new(Service)
	for name, info := range map[string]*auth.TokenInfo{
		"noInfo":   nil,
		"noGrant":  {},
		"badGrant": {Extra: map[string]any{"grant": "invalid"}},
		"nilGrant": {Extra: map[string]any{"grant": (*grant)(nil)}},
	} {
		t.Run(name, func(t *testing.T) {
			var h http.Handler = http.HandlerFunc(s.serve)
			r := httptest.NewRequest("POST", "/mcp", nil)
			if info != nil {
				verify := func(context.Context, string, *http.Request) (*auth.TokenInfo, error) {
					return info, nil
				}
				h = auth.RequireBearerToken(verify, &auth.RequireBearerTokenOptions{AllowMissingExpiration: true})(h)
				r.Header.Set("Authorization", "Bearer test")
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", w.Code)
			}
		})
	}
}

// A pipe has no socket buffers: the client can stall either direction exactly
// one byte into the request or response, with real connection deadlines.
type pipeResponse struct {
	net.Conn
	header http.Header
}

func (p pipeResponse) Header() http.Header { return p.header }
func (pipeResponse) WriteHeader(int)       {}
func (pipeResponse) Flush()                {}

func TestRevokeUnblocksIO(t *testing.T) {
	t.Parallel()
	for _, direction := range []string{"read", "write"} {
		t.Run(direction, func(t *testing.T) {
			s, err := Listen()
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			token, err := s.Issue("alpha")
			if err != nil {
				t.Fatal(err)
			}
			conn, peer := net.Pipe()
			defer peer.Close()
			defer conn.Close()
			r := httptest.NewRequest("POST", s.URL(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
			r.Header.Set("Authorization", "Bearer "+token)
			r.Header.Set("Accept", "application/json, text/event-stream")
			r.Header.Set("Content-Type", "application/json")
			if direction == "read" {
				r.Body = conn
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				s.http.Handler.ServeHTTP(pipeResponse{conn, make(http.Header)}, r)
			}()
			peer.SetDeadline(time.Now().Add(10 * time.Second))
			if direction == "read" {
				_, err = peer.Write([]byte("{"))
			} else {
				_, err = peer.Read(make([]byte, 1))
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
				t.Fatal("request finished before revocation")
			default:
			}
			s.Revoke("alpha")
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatalf("revocation left HTTP %s blocked", direction)
			}
		})
	}
}
