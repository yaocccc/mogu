package daemon

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/secure"
)

func TestWebLocalAccess(t *testing.T) {
	f := newPairFixture(t, "")
	ui := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	app := httptest.NewServer(f.s.WithWeb(ui, true))
	defer app.Close()
	locked := httptest.NewServer(f.s.WithWeb(ui, false))
	defer locked.Close()
	post := func(base, origin string, want int) string {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, base+"/web/local", nil)
		require.NoError(t, err)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Thatf(t, res.StatusCode == want, "status %d, want %d", res.StatusCode, want)
		if want != 200 {
			return ""
		}
		require.That(t, res.Header.Get("Cache-Control") == "no-store", "cacheable local access")
		b, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		return string(b)
	}
	post(locked.URL, locked.URL, 403)
	post(app.URL, "", 403)
	post(app.URL, "http://other.example", 403)
	cred := post(app.URL, app.URL, 200)
	require.That(t, strings.HasPrefix(cred, proto.DeviceCredentialPrefix) && len(f.s.pairing.list()) == 0, "unexpected device registration")
	for _, origin := range []string{"", "http://other.example", app.URL} {
		ws, _, err := websocket.Dial(t.Context(), wsURL(app.URL, proto.WSPath), &websocket.DialOptions{Subprotocols: publicOffer(proto.WSPath), HTTPHeader: http.Header{"Origin": {origin}}})
		require.NoError(t, err)
		defer ws.CloseNow()
		c, err := secure.Client(t.Context(), ws, cred, 128<<20)
		if origin != app.URL {
			require.That(t, err == secure.ErrUnauthorized, "local credential admitted without same origin")
			continue
		}
		require.NoError(t, err)
		require.That(t, daemonInfo(t, c).Protocol == proto.Version, "missing RPC")
	}
	f.refuseDevice(t, cred)
}

func TestWebOrigin(t *testing.T) {
	for _, tc := range []struct {
		local, remote, host string
		ok                  bool
	}{
		{"127.0.0.2", "127.0.0.1", "127.0.0.2:88", true},
		{"::1", "::1", "[::1]:88", true},
		{"127.0.0.1", "127.0.0.1", "localhost:88", true},
		{"127.0.0.1", "127.0.0.1", "other.example:88", false},
		{"127.0.0.1", "127.0.0.1", "127.0.0.1:89", false},
		{"127.0.0.1", "10.0.0.1", "127.0.0.1:88", false},
		{"10.0.0.1", "127.0.0.1", "127.0.0.1:88", false},
	} {
		ctx := context.WithValue(t.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP(tc.local), Port: 88})
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://"+tc.host+"/web/local", nil)
		r.RemoteAddr = net.JoinHostPort(tc.remote, "9876")
		r.Header.Set("Origin", "http://"+tc.host)
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
		require.Thatf(t, localWebOrigin(r) == tc.ok, "origin check for %+v", tc)
	}
}
