package client

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

// Plain ws:// to a private IPv4 literal is allowed without any list; the
// peer is pinned to that IP and port (80 when omitted).
func TestCheckedAddressPrivateIPv4(t *testing.T) {
	t.Parallel()
	for addr, want := range map[string]string{
		"ws://10.0.0.5:8888/ws":       "10.0.0.5:8888",
		"ws://10.0.0.5:8888/p/w":      "10.0.0.5:8888",
		"ws://10.0.0.6/ws":            "10.0.0.6:80",
		"ws://172.16.0.1:1/ws":        "172.16.0.1:1",
		"ws://172.31.255.254:2/ws":    "172.31.255.254:2",
		"ws://192.168.31.141:8765/ws": "192.168.31.141:8765",
		"WS://192.168.31.141:8765/ws": "192.168.31.141:8765",
	} {
		u, peer, err := checkedAddress(addr)
		if err != nil || peer.loopback || peer.exact != want {
			t.Errorf("%s: %+v %v", addr, peer, err)
			continue
		}
		if u.Scheme != "ws" || !AddressAllowed(addr) || !PlainPrivateAddress(addr) {
			t.Errorf("%s: not allowed as plain private", addr)
		}
	}
	for _, addr := range []string{
		"ws://8.8.8.8/ws", "ws://172.32.0.1/ws", "ws://172.15.255.255/ws", "ws://100.64.0.1/ws", "ws://169.254.1.1/ws",
		"ws://11.0.0.1/ws", "ws://192.169.0.1/ws", "ws://0.0.0.0/ws", "ws://255.255.255.255/ws",
		"ws://010.0.0.5/ws", "ws://[::ffff:10.0.0.5]/ws", "ws://[fd00::1]/ws", "ws://box.lan/ws", "ws://10.0.0.5.nip.io/ws",
		"ws://u@10.0.0.5:8888/ws", "ws://10.0.0.5:8888/ws?x=1", "ws://10.0.0.5:8888/ws#pin=1234567", "ws://10.0.0.5:0/ws",
		"ws://10.0.0.5:65536/ws", "ws://10.0.0.5/%2Fws", "http://10.0.0.5/ws",
	} {
		if _, _, err := checkedAddress(addr); !errors.Is(err, ErrPairAddress) {
			t.Errorf("%s accepted", addr)
		}
		if AddressAllowed(addr) || PlainPrivateAddress(addr) {
			t.Errorf("%s: allowed", addr)
		}
	}
	// wss:// and loopback are unchanged, and not "plain private".
	if _, peer, err := checkedAddress("wss://box.example/ws"); err != nil || peer != (peerRule{}) || PlainPrivateAddress("wss://box.example/ws") {
		t.Fatalf("wss: %+v %v", peer, err)
	}
	if _, peer, err := checkedAddress("wss://10.0.0.5/ws"); err != nil || peer != (peerRule{}) {
		t.Fatalf("wss private: %+v %v", peer, err)
	}
	if _, peer, err := checkedAddress("ws://127.0.0.1:1/ws"); err != nil || !peer.loopback || PlainPrivateAddress("ws://127.0.0.1:1/ws") {
		t.Fatalf("loopback: %+v %v", peer, err)
	}
	if u, err := PairingURL("ws://10.0.0.5:8888/ws"); err != nil || u != "ws://10.0.0.5:8888/pair" {
		t.Fatalf("PairingURL: %q %v", u, err)
	}
}

// The private address pins the resolved peer: a connection anywhere else is
// refused before any request is sent, and no proxy or redirect is used.
func TestPrivateAddressPinsPeer(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(srv.Close)
	_, peer, err := checkedAddress("ws://10.0.0.5:8888/ws")
	require.NoError(t, err)
	hc := pairHTTPClient(peer)
	if tr, ok := hc.Transport.(*http.Transport); !ok || tr.Proxy != nil || hc.CheckRedirect == nil {
		t.Fatal("proxy or redirects enabled")
	}
	resp, err := hc.Get(srv.URL)
	if err == nil {
		resp.Body.Close()
	}
	require.Thatf(t, err != nil && hits.Load() == 0, "connected elsewhere: %v hits=%d", err, hits.Load())
	ok := requireExact("10.0.0.5:8888")
	require.That(t, ok("tcp", "10.0.0.5:8888", nil) == nil && ok("tcp", "[::ffff:10.0.0.5]:8888", nil) == nil, "expected peer refused")
	for _, p := range []string{"10.0.0.5:8889", "10.0.0.6:8888", "127.0.0.1:8888", "[fd00::1]:8888", "bad"} {
		if ok("tcp", p, nil) == nil {
			t.Errorf("%s accepted", p)
		}
	}
}

// No device credential is sent during the TCP upgrade, even on HTTP 401.
func TestDialUnauthorized(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "SECRET body", status)
		}))
		c, err := Dial(t.Context(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws", dialTestCredential)
		srv.Close()
		require.Thatf(t, c == nil && err != nil && !errors.Is(err, ErrUnauthorized) && errors.Is(err, ErrDaemonProtocol) == (status == http.StatusUnauthorized) && !strings.Contains(err.Error(), "SECRET"), "%d: %v", status, err)
	}
}
