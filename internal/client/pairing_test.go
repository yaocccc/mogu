package client

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/secure"
	"github.com/yaocccc/mogu/internal/secure/securetest"
)

const (
	testInvite     = "0123456"
	testCredential = "mogu_dev_AbCdEfGhIjKlMnOpQrStUv_-0123"
)

// pairSeen is what the fake daemon observed on the upgrade request.
type pairSeen struct {
	path, query, auth, cookie, protocol string
	first                               pairRequest
}

type pairServer struct {
	url    string
	seen   chan pairSeen
	closed chan struct{}
	hits   atomic.Int32
}

type pairPeer struct {
	*secure.Conn
	raw *websocket.Conn
}

// newPairServer runs script after reading the first encrypted message. With tls the
// server's certificate becomes the trusted root for the test.
func newPairServer(t *testing.T, tls bool, script func(ctx context.Context, c *pairPeer)) *pairServer {
	t.Helper()
	s := &pairServer{seen: make(chan pairSeen, 4), closed: make(chan struct{}, 4)}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		seen := pairSeen{path: r.URL.Path, query: r.URL.RawQuery, auth: r.Header.Get("Authorization"), cookie: r.Header.Get("Cookie"), protocol: r.Header.Get("Sec-WebSocket-Protocol")}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{proto.WSSubprotocol}})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		c, err := secure.PairServer(r.Context(), ws, func() ([32]byte, bool) {
			return sha256.Sum256([]byte(testInvite)), true
		}, 1024)
		if err != nil {
			return
		}
		if err := securetest.Read(r.Context(), c, &seen.first); err != nil {
			s.seen <- seen
			return
		}
		s.seen <- seen
		script(r.Context(), &pairPeer{c, ws})
		// Wait for the client to go away.
		for {
			if _, _, err := c.Read(r.Context()); err != nil {
				s.closed <- struct{}{}
				return
			}
		}
	})
	var srv *httptest.Server
	if tls {
		srv = httptest.NewTLSServer(h)
		old := pairRootCAs
		pool := srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
		pairRootCAs = pool
		t.Cleanup(func() { pairRootCAs = old })
		s.url = "wss" + strings.TrimPrefix(srv.URL, "https")
	} else {
		srv = httptest.NewServer(h)
		s.url = "ws" + strings.TrimPrefix(srv.URL, "http")
	}
	t.Cleanup(srv.Close)
	return s
}

func send(ctx context.Context, c *pairPeer, v any) {
	_ = securetest.Write(ctx, c.Conn, v)
}

func pendingFrame() map[string]any {
	return map[string]any{"state": "pending", "check": "042917", "expiresAt": time.Now().Add(time.Minute).UnixMilli()}
}

func approvedFrame() map[string]any {
	return map[string]any{"state": "approved", "credential": testCredential, "deviceId": "dev_01"}
}

func noSecret(t *testing.T, err error) {
	t.Helper()
	if err != nil && (strings.Contains(err.Error(), testInvite) || strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), "SERVER")) {
		t.Fatalf("error leaks input: %q", err)
	}
}

func TestPairingURL(t *testing.T) {
	for in, want := range map[string]string{
		"ws://127.0.0.1:8765/ws":        "ws://127.0.0.1:8765/pair",
		"ws://LOCALHOST:8765":           "ws://localhost:8765/pair",
		"ws://[::1]:1/":                 "ws://[::1]:1/pair",
		"ws://127.9.9.9/ws/":            "ws://127.9.9.9/pair",
		"wss://Mogu.Example.com/foo/ws": "wss://mogu.example.com/foo/pair",
		"wss://h.example/":              "wss://h.example/pair",
		"WSS://h.example:443/a/b/ws":    "wss://h.example:443/a/b/pair",
		"ws://10.0.0.1/ws":              "ws://10.0.0.1/pair",
		"ws://192.168.1.2:8765/ws":      "ws://192.168.1.2:8765/pair",
		"ws://172.31.0.9:1/a/ws":        "ws://172.31.0.9:1/a/pair",
	} {
		got, err := PairingURL(in)
		if err != nil || got != want {
			t.Errorf("PairingURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "http://127.0.0.1/ws", "https://h/ws",
		"ws://example.com/ws", "ws://8.8.8.8/ws", "ws://172.32.0.1/ws", "ws://100.64.0.1/ws", "ws://010.0.0.1/ws",
		"ws://[::ffff:10.0.0.1]/ws", "ws://[fd00::1]/ws", "ws://box.lan/ws", "ws://localhost.example/ws", "ws://0.0.0.0/ws",
		"wss://user:pw@h/ws", "wss://h/ws?token=x", "wss://h/ws?", "wss://h/ws#f", "wss://h/a%2Fb/ws",
		"wss://h:0/ws", "wss://h:99999/ws", "wss://h:/ws", "wss:///ws", "wss://h/w s", "wss://h/\x01", "wss:h",
	} {
		if got, err := PairingURL(in); !errors.Is(err, ErrPairAddress) || got != "" {
			t.Errorf("PairingURL(%q) = %q, %v; want ErrPairAddress", in, got, err)
		}
	}
}

func TestPairDaemonApprovedAfterPending(t *testing.T) {
	t.Setenv(proto.EnvToken, "ENV-MASTER-TOKEN")
	for _, tls := range []bool{false, true} {
		s := newPairServer(t, tls, func(ctx context.Context, c *pairPeer) {
			send(ctx, c, pendingFrame())
			send(ctx, c, approvedFrame())
		})
		var events []string
		cred, err := PairDaemon(t.Context(), s.url+"/prefix/ws", testInvite, "  my laptop ", func(check string) {
			events = append(events, "pending:"+check)
		})
		require.Thatf(t, err == nil && cred == testCredential, "tls=%v: %q %v", tls, cred, err)
		require.Thatf(t, len(events) == 1 && events[0] == "pending:042917", "tls=%v: callbacks %v", tls, events)
		seen := <-s.seen
		// The upgrade contains only the public transport identifier.
		if seen.path != "/prefix/pair" || seen.query != "" || seen.auth != "" || seen.cookie != "" || seen.protocol != proto.WSSubprotocol {
			t.Fatalf("tls=%v: upgrade leaked or misrouted: %+v", tls, seen)
		}
		require.Thatf(t, seen.first.Version == proto.AuthVersion && seen.first.Invite == testInvite && seen.first.Label == "my laptop", "tls=%v: first frame %+v", tls, seen.first)
		select {
		case <-s.closed:
		case <-time.After(3 * time.Second):
			t.Fatalf("tls=%v: connection left open", tls)
		}
		if s.hits.Load() != 1 {
			t.Fatalf("tls=%v: %d connections", tls, s.hits.Load())
		}
	}
}

// Every out-of-order, malformed or refused reply fails without a credential;
// the credential is never accepted before the check code was shown.
func TestPairDaemonInvalidReplies(t *testing.T) {
	cases := []struct {
		name    string
		script  func(ctx context.Context, c *pairPeer)
		want    error
		pending bool
	}{
		{"approved first", func(ctx context.Context, c *pairPeer) { send(ctx, c, approvedFrame()) }, ErrPairProtocol, false},
		{"denied first", func(ctx context.Context, c *pairPeer) { send(ctx, c, map[string]any{"state": "failed"}) }, ErrPairRejected, false},
		{"closed first", func(ctx context.Context, c *pairPeer) {
			c.raw.Close(websocket.StatusPolicyViolation, "SERVER-DETAIL")
		}, ErrPairRejected, false},
		{"bad json", func(ctx context.Context, c *pairPeer) { c.Write(ctx, websocket.MessageText, []byte("{SERVER")) }, ErrPairProtocol, false},
		{"binary", func(ctx context.Context, c *pairPeer) {
			c.raw.Write(ctx, websocket.MessageBinary, []byte(`{"state":"pending"}`))
		}, ErrPairRejected, false},
		{"plaintext", func(ctx context.Context, c *pairPeer) {
			c.raw.Write(ctx, websocket.MessageText, []byte(`{"state":"pending","check":"042917","expiresAt":1}`))
		}, ErrPairRejected, false},
		{"bad check", func(ctx context.Context, c *pairPeer) {
			send(ctx, c, map[string]any{"state": "pending", "check": "04a917", "expiresAt": 1})
		}, ErrPairProtocol, false},
		{"short check", func(ctx context.Context, c *pairPeer) {
			send(ctx, c, map[string]any{"state": "pending", "check": "12345", "expiresAt": 1})
		}, ErrPairProtocol, false},
		{"no expiry", func(ctx context.Context, c *pairPeer) {
			send(ctx, c, map[string]any{"state": "pending", "check": "123456"})
		}, ErrPairProtocol, false},
		{"credential in pending", func(ctx context.Context, c *pairPeer) {
			f := pendingFrame()
			f["credential"] = testCredential
			send(ctx, c, f)
		}, ErrPairProtocol, false},
		{"oversized", func(ctx context.Context, c *pairPeer) {
			c.Write(ctx, websocket.MessageText, []byte(`{"state":"pending","pad":"`+strings.Repeat("x", 8192)+`"}`))
		}, ErrPairRejected, false},
		{"pending twice", func(ctx context.Context, c *pairPeer) {
			send(ctx, c, pendingFrame())
			send(ctx, c, pendingFrame())
		}, ErrPairProtocol, true},
		{"denied", func(ctx context.Context, c *pairPeer) {
			send(ctx, c, pendingFrame())
			send(ctx, c, map[string]any{"state": "denied", "credential": testCredential})
		}, ErrPairRejected, true},
		{"closed after pending", func(ctx context.Context, c *pairPeer) {
			send(ctx, c, pendingFrame())
			c.raw.Close(websocket.StatusNormalClosure, "")
		}, ErrPairRejected, true},
		{"bad credential prefix", func(ctx context.Context, c *pairPeer) {
			send(ctx, c, pendingFrame())
			send(ctx, c, map[string]any{"state": "approved", "credential": "token_AbCdEfGhIjKlMnOpQr", "deviceId": "d"})
		}, ErrPairProtocol, true},
		{"short credential", func(ctx context.Context, c *pairPeer) {
			send(ctx, c, pendingFrame())
			send(ctx, c, map[string]any{"state": "approved", "credential": "mogu_dev_abc", "deviceId": "d"})
		}, ErrPairProtocol, true},
		{"unsafe credential", func(ctx context.Context, c *pairPeer) {
			send(ctx, c, pendingFrame())
			send(ctx, c, map[string]any{"state": "approved", "credential": "mogu_dev_AbCdEfGhIjKlMnOp\x1b[2J", "deviceId": "d"})
		}, ErrPairProtocol, true},
		{"no device id", func(ctx context.Context, c *pairPeer) {
			send(ctx, c, pendingFrame())
			send(ctx, c, map[string]any{"state": "approved", "credential": testCredential})
		}, ErrPairProtocol, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newPairServer(t, false, tc.script)
			called := false
			cred, err := PairDaemon(t.Context(), s.url+"/ws", testInvite, "", func(string) { called = true })
			require.Thatf(t, cred == "" && errors.Is(err, tc.want), "got %q %v; want %v", cred, err, tc.want)
			require.Thatf(t, called == tc.pending, "pending callback called=%v", called)
			noSecret(t, err)
		})
	}
}

func TestPairDaemonCancelWhileWaiting(t *testing.T) {
	s := newPairServer(t, false, func(ctx context.Context, c *pairPeer) { send(ctx, c, pendingFrame()) })
	ctx, cancel := context.WithCancel(t.Context())
	start := time.Now()
	cred, err := PairDaemon(ctx, s.url+"/ws", testInvite, "x", func(string) {
		time.AfterFunc(50*time.Millisecond, cancel)
	})
	if cred != "" || !errors.Is(err, context.Canceled) || time.Since(start) > 2*time.Second {
		t.Fatalf("%q %v after %v", cred, err, time.Since(start))
	}
	select {
	case <-s.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("cancel left the connection open")
	}
}

// Plain ws:// stays on loopback or a private IPv4 literal: other hosts are
// refused before dialing, and the resolved peer of every connection is checked.
func TestPairDaemonRefusesNonLoopback(t *testing.T) {
	for _, addr := range []string{"ws://example.com/ws", "ws://8.8.8.8:8765/ws", "ws://localhost.example/ws", "http://127.0.0.1/ws"} {
		called := false
		cred, err := PairDaemon(t.Context(), addr, testInvite, "", func(string) { called = true })
		require.Thatf(t, cred == "" && errors.Is(err, ErrPairAddress) && !called, "%s: %q %v", addr, cred, err)
	}
	for _, peer := range []string{"10.1.2.3:80", "[2001:db8::1]:443", "localhost:1", "bad"} {
		require.Thatf(t, requireLoopback("tcp", peer, nil) != nil, "peer %s allowed", peer)
	}
	for _, peer := range []string{"127.0.0.1:1", "127.5.0.1:80", "[::1]:8765"} {
		if err := requireLoopback("tcp", peer, nil); err != nil {
			t.Fatalf("peer %s refused: %v", peer, err)
		}
	}
}

func TestPairDaemonRefusesRedirectAndRejectedUpgrade(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhere.Add(1) }))
	t.Cleanup(other.Close)
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/pair", http.StatusFound)
	}))
	t.Cleanup(redirect.Close)
	cred, err := PairDaemon(t.Context(), "ws"+strings.TrimPrefix(redirect.URL, "http")+"/ws", testInvite, "", func(string) {})
	if cred != "" || !errors.Is(err, ErrPairUnreachable) || elsewhere.Load() != 0 {
		t.Fatalf("redirect: %q %v hits=%d", cred, err, elsewhere.Load())
	}
	noSecret(t, err)

	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "SERVER-SECRET-DETAIL", http.StatusForbidden)
	}))
	t.Cleanup(refused.Close)
	cred, err = PairDaemon(t.Context(), "ws"+strings.TrimPrefix(refused.URL, "http")+"/ws", testInvite, "", func(string) {})
	require.Thatf(t, cred == "" && errors.Is(err, ErrPairRejected), "403: %q %v", cred, err)
	noSecret(t, err)

	// Nothing listening.
	l := httptest.NewServer(http.NotFoundHandler())
	addr := "ws" + strings.TrimPrefix(l.URL, "http") + "/ws"
	l.Close()
	if _, err := PairDaemon(t.Context(), addr, testInvite, "", func(string) {}); !errors.Is(err, ErrPairUnreachable) {
		t.Fatalf("closed port: %v", err)
	}
}

// Malformed input never dials.
func TestPairDaemonRejectsInput(t *testing.T) {
	s := newPairServer(t, false, func(context.Context, *pairPeer) {})
	addr := s.url + "/ws"
	for name, call := range map[string]func() (string, error){
		"empty invite": func() (string, error) { return PairDaemon(t.Context(), addr, "", "", func(string) {}) },
		"six digits":   func() (string, error) { return PairDaemon(t.Context(), addr, "012345", "", func(string) {}) },
		"eight digits": func() (string, error) { return PairDaemon(t.Context(), addr, "01234567", "", func(string) {}) },
		"non-digit":    func() (string, error) { return PairDaemon(t.Context(), addr, "123456a", "", func(string) {}) },
		"space invite": func() (string, error) { return PairDaemon(t.Context(), addr, "a b", "", func(string) {}) },
		"long invite": func() (string, error) {
			return PairDaemon(t.Context(), addr, strings.Repeat("a", 257), "", func(string) {})
		},
		"nil callback":  func() (string, error) { return PairDaemon(t.Context(), addr, testInvite, "", nil) },
		"bidi label":    func() (string, error) { return PairDaemon(t.Context(), addr, testInvite, "a\u202eb", func(string) {}) },
		"control label": func() (string, error) { return PairDaemon(t.Context(), addr, testInvite, "a\nb", func(string) {}) },
		"long label": func() (string, error) {
			return PairDaemon(t.Context(), addr, testInvite, strings.Repeat("名", 65), func(string) {})
		},
	} {
		if cred, err := call(); cred != "" || !errors.Is(err, ErrPairInput) {
			t.Fatalf("%s: %q %v", name, cred, err)
		}
	}
	if s.hits.Load() != 0 {
		t.Fatalf("invalid input dialed %d times", s.hits.Load())
	}
}

func TestPairRequestShape(t *testing.T) {
	b, _ := json.Marshal(pairRequest{Invite: "i", Label: "l"})
	if string(b) != `{"invite":"i","label":"l"}` {
		t.Fatal(string(b))
	}
}
