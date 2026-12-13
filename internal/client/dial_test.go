package client

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/secure/securetest"
)

const dialTestCredential = "mogu_dev_dialTestCredential00001"

// countingServer accepts any WebSocket upgrade and counts the requests.
func countingServer(t *testing.T, tls bool) (string, *atomic.Int32, chan string) {
	t.Helper()
	var hits atomic.Int32
	auths := make(chan string, 8)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		auths <- r.Header.Get("Authorization")
		c, err := securetest.Accept(w, r, dialTestCredential)
		if err != nil {
			return
		}
		defer c.CloseNow()
		c.Read(r.Context())
	})
	if tls {
		srv := httptest.NewTLSServer(h)
		t.Cleanup(srv.Close)
		old := pairRootCAs
		pairRootCAs = srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
		t.Cleanup(func() { pairRootCAs = old })
		return "wss" + strings.TrimPrefix(srv.URL, "https") + "/ws", &hits, auths
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws", &hits, auths
}

// Anything but a paired device credential (an old master token, a bare or
// short prefix) is refused before any connection, with a fixed message.
func TestDialRefusesNonDeviceCredentialWithoutSending(t *testing.T) {
	address, hits, _ := countingServer(t, false)
	for _, tok := range []string{"", "SECRETmasterTOKEN0123456789abcdef", "mogu_dev_", "mogu_dev_SECRET", "mogu_dev_SECRET with space 0000", "Mogu_dev_SECRETcredential000001"} {
		c, err := Dial(t.Context(), address, tok)
		require.Thatf(t, c == nil && errors.Is(err, ErrNotPaired) && !strings.Contains(err.Error(), "SECRET"), "%q: %v", tok, err)
		if err := ProbeDaemon(t.Context(), address, tok); !errors.Is(err, ErrNotPaired) {
			t.Fatalf("probe %q: %v", tok, err)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("%d requests reached the daemon", hits.Load())
	}
}

// Plain ws:// is allowed only to loopback or a private IPv4 literal;
// addresses with credentials, query or fragment are refused before dialing,
// without quoting them.
func TestDialRefusesUnsafeAddressWithoutDialing(t *testing.T) {
	for _, a := range []string{
		"ws://8.8.8.8:8765/ws", "ws://172.32.0.1/ws", "ws://100.64.0.1/ws", "ws://box.lan/ws", "ws://example.com/ws",
		"ws://u:SECRET@10.0.0.1/ws", "ws://10.0.0.1/ws?token=SECRET", "ws://127.0.0.1.example.com/ws",
		"http://127.0.0.1/ws", "ws://u:SECRET@127.0.0.1/ws", "ws://127.0.0.1/ws?token=SECRET",
		"ws://127.0.0.1/ws#pin=SECRET", "ws://127.0.0.1/%2Fws", "SECRET",
	} {
		c, err := Dial(t.Context(), a, dialTestCredential)
		if c != nil || !errors.Is(err, errDaemonURL) || strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), dialTestCredential) {
			t.Fatalf("%q: %v", a, err)
		}
	}
}

// Loopback ws:// (also by name) and wss:// work and keep the /ws path; the
// credential is never sent in the upgrade.
func TestDialAcceptsLoopbackAndTLS(t *testing.T) {
	for _, tls := range []bool{false, true} {
		address, _, auths := countingServer(t, tls)
		for _, a := range []string{address, strings.Replace(address, "127.0.0.1", "localhost", 1)} {
			if tls && strings.Contains(a, "localhost") {
				continue // the test certificate names 127.0.0.1 and example.com
			}
			c, err := Dial(t.Context(), a, dialTestCredential)
			require.Thatf(t, err == nil, "%s: %v", a, err)
			if !strings.HasSuffix(c.URL(), "/ws") {
				t.Fatalf("path changed: %s", c.URL())
			}
			c.Close()
			if got := <-auths; got != "" {
				t.Fatalf("authorization %q", got)
			}
		}
	}
}

// A redirect is not followed: the credential never reaches the target.
func TestDialRefusesRedirect(t *testing.T) {
	elsewhere, hits, _ := countingServer(t, false)
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http"+strings.TrimPrefix(elsewhere, "ws"), http.StatusFound)
	}))
	t.Cleanup(redirect.Close)
	c, err := Dial(t.Context(), "ws"+strings.TrimPrefix(redirect.URL, "http")+"/ws", dialTestCredential)
	if c != nil || err == nil || hits.Load() != 0 {
		t.Fatalf("redirect followed: %v hits=%d", err, hits.Load())
	}
}

// The TCP client ignores proxy settings, so a loopback or tunnel address is
// never handed to a proxy.
func TestDialTransportUsesNoProxy(t *testing.T) {
	for _, peer := range []peerRule{{}, {loopback: true}, {exact: "192.168.31.141:8888"}} {
		hc := pairHTTPClient(peer)
		tr, ok := hc.Transport.(*http.Transport)
		require.Thatf(t, ok && tr.Proxy == nil && hc.CheckRedirect != nil, "peer=%+v: proxy or redirects enabled", peer)
	}
}
