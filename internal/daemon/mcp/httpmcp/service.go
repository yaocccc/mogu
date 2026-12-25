// Package httpmcp provides a loopback-only Streamable HTTP endpoint. The host
// issues a bearer credential for each session and revokes it at session end.
// MCP session IDs only address connections within an authenticated grant.
package httpmcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yaocccc/mogu/internal/daemon/mcp"
)

// Service serves all host sessions on a single private endpoint.
type Service struct {
	http  *http.Server
	tools []mcp.Tool
	wg    sync.WaitGroup

	mu     sync.Mutex
	grants map[string]*grant // nil after Close
}

type grant struct {
	digest         [sha256.Size]byte
	server         *sdk.Server // nil while Issue binds the tools
	legacy, modern http.Handler
	// Protected by Service.mu. A nil map means no new requests can enter.
	active   map[*http.Request]context.CancelFunc
	requests sync.WaitGroup
}

// Listen binds an ephemeral IPv4 loopback port and starts serving.
func Listen(tools ...mcp.Tool) (*Service, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &Service{tools: slices.Clone(tools), grants: make(map[string]*grant)}
	authenticate := auth.RequireBearerToken(s.verify, &auth.RequireBearerTokenOptions{AllowMissingExpiration: true})
	protected := authenticate(http.HandlerFunc(s.serve))
	s.http = &http.Server{
		Addr:              l.Addr().String(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       time.Minute,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Host != s.http.Addr || len(r.Header.Values("Origin")) != 0:
				http.Error(w, "forbidden", http.StatusForbidden)
			case r.URL.Path != "/mcp":
				http.NotFound(w, r)
			default:
				protected.ServeHTTP(w, r)
			}
		}),
	}
	s.wg.Go(func() { _ = s.http.Serve(l) })
	return s, nil
}

// URL returns the endpoint, never a credential.
func (s *Service) URL() string { return "http://" + s.http.Addr + "/mcp" }

// Issue binds tools once for session. Pass the returned secret only in the
// Authorization header (Bearer scheme). Revoke before issuing a replacement.
func (s *Service) Issue(session string) (string, error) {
	if session == "" {
		return "", errors.New("empty session")
	}
	// Reserve the session before invoking host code, but never hold mu across
	// binding. Revoke may remove this reservation and Issue may replace it.
	g := new(grant)
	s.mu.Lock()
	if s.grants == nil {
		s.mu.Unlock()
		return "", http.ErrServerClosed
	}
	if s.grants[session] != nil {
		s.mu.Unlock()
		return "", errors.New("session already authorized")
	}
	s.grants[session] = g
	s.mu.Unlock()

	server := mcp.NewServer(session, s.tools...)
	server.AddReceivingMiddleware(cancelOnDisconnect)
	get := func(*http.Request) *sdk.Server { return server }
	opts := sdk.StreamableHTTPOptions{MaxRequestBodyBytes: 1 << 20, SessionTimeout: 30 * time.Minute}
	g.legacy = sdk.NewStreamableHTTPHandler(get, &opts)
	opts.Stateless = true
	opts.PropagateRequestCancellation = true
	g.modern = sdk.NewStreamableHTTPHandler(get, &opts)
	var key [32]byte
	rand.Read(key[:])
	credential := base64.RawURLEncoding.EncodeToString(key[:])

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.grants[session] != g {
		return "", errors.New("session revoked during authorization")
	}
	g.server = server
	g.active = make(map[*http.Request]context.CancelFunc)
	g.digest = sha256.Sum256([]byte(credential))
	return credential, nil
}

func (s *Service) verify(_ context.Context, token string, r *http.Request) (*auth.TokenInfo, error) {
	if len(r.Header.Values("Authorization")) != 1 {
		return nil, auth.ErrInvalidToken
	}
	r.Header.Del("Authorization")
	digest := sha256.Sum256([]byte(token))
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.grants {
		if g.server != nil && subtle.ConstantTimeCompare(digest[:], g.digest[:]) == 1 {
			return &auth.TokenInfo{Extra: map[string]any{"grant": g}}, nil
		}
	}
	return nil, auth.ErrInvalidToken
}

func (s *Service) serve(w http.ResponseWriter, r *http.Request) {
	info := auth.TokenInfoFromContext(r.Context())
	if info == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	g, ok := info.Extra["grant"].(*grant)
	if !ok || g == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	info.Extra = map[string]any{"request": ctx}
	h := g.legacy
	id := r.Header.Get("Mcp-Session-Id")
	version := r.Header.Get("Mcp-Protocol-Version")
	if version >= "2026-07-28" {
		h = g.modern
		r.Header.Del("Mcp-Session-Id")
		id = ""
	} else if r.Method == http.MethodDelete && version != "" && version != "2025-06-18" && version != "2025-11-25" {
		// Reject unsupported versions before interrupting any requests below.
		http.Error(w, "unsupported protocol version", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	if g.active == nil {
		s.mu.Unlock()
		http.Error(w, "revoked", http.StatusUnauthorized)
		return
	}
	// SDK session deletion waits for calls to finish, so stop this connection's
	// requests before DELETE and don't admit new ones while it drains.
	if id != "" {
		for req, stop := range g.active {
			if req.Header.Get("Mcp-Session-Id") != id {
				continue
			}
			if req.Method == http.MethodDelete {
				s.mu.Unlock()
				http.Error(w, "session closing", http.StatusNotFound)
				return
			}
			if r.Method == http.MethodDelete {
				stop()
			}
		}
	}
	g.requests.Add(1)
	g.active[r] = func() {
		cancel()
		// Context cancellation alone cannot interrupt stalled request bodies
		// or response writes. Set deadlines only when aborting, never while
		// a tool is waiting for an answer.
		rc := http.NewResponseController(w)
		now := time.Now()
		rc.SetReadDeadline(now)
		rc.SetWriteDeadline(now)
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(g.active, r)
		s.mu.Unlock()
		g.requests.Done()
	}()
	h.ServeHTTP(w, r.WithContext(ctx))
}

// Handshake-based sessions outlive their initial POST. In addition to the SDK's
// cancellation notifications, observe the actual call's POST: we don't resume
// disconnected streams. Keep the SDK context for progress routing.
func cancelOnDisconnect(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
		if method == "tools/call" {
			extra := req.GetExtra()
			if extra == nil || extra.TokenInfo == nil {
				return nil, auth.ErrInvalidToken
			}
			post, ok := extra.TokenInfo.Extra["request"].(context.Context)
			if !ok || post == nil {
				return nil, auth.ErrInvalidToken
			}
			var cancel context.CancelFunc
			ctx, cancel = context.WithCancel(ctx)
			defer cancel()
			stop := context.AfterFunc(post, cancel)
			defer stop()
			if err := post.Err(); err != nil {
				return nil, err
			}
		}
		return next(ctx, method, req)
	}
}

// Revoke immediately rejects the credential and cancels its pending calls.
func (s *Service) Revoke(session string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g := s.grants[session]; g != nil {
		delete(s.grants, session)
		s.stopGrantLocked(g)
	}
}

// Called under Service.mu. Wait outside the lock for racing handshakes before
// collecting SDK sessions; an in-flight tool can itself trigger revocation.
func (s *Service) stopGrantLocked(g *grant) {
	if g.server == nil {
		return
	}
	for _, abort := range g.active {
		abort()
	}
	g.active = nil
	s.wg.Go(func() {
		g.requests.Wait()
		for session := range g.server.Sessions() {
			session.Close()
		}
	})
}

// Close revokes all credentials and shuts down the endpoint.
func (s *Service) Close() error {
	s.mu.Lock()
	for _, g := range s.grants {
		s.stopGrantLocked(g)
	}
	s.grants = nil
	s.mu.Unlock()
	err := s.http.Close()
	s.wg.Wait()
	return err
}
