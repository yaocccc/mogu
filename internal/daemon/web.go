package daemon

import (
	"crypto/rand"
	"net"
	"net/http"
	"strconv"

	"github.com/yaocccc/mogu/internal/proto"
)

// WithWeb adds the bundled UI to the TCP listener. The local credential
// lives only for this handler's lifetime and never enters the device list.
func (s *Server) WithWeb(ui http.Handler, autoConnect bool) http.Handler {
	var credential string
	if autoConnect {
		credential = proto.DeviceCredentialPrefix + rand.Text()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/web/local":
			w.Header().Set("Cache-Control", "no-store")
			if r.Method != http.MethodPost || r.URL.RawQuery != "" || credential == "" || !localWebOrigin(r) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			_, _ = w.Write([]byte(credential))
		case proto.WSPath:
			if credential != "" && localWebOrigin(r) {
				s.serveTCP(w, r, credential)
				return
			}
			s.ServeHTTP(w, r)
		case proto.HealthPath, proto.PairPath:
			s.ServeHTTP(w, r)
		default:
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			ui.ServeHTTP(w, r)
		}
	})
}

// Both ends must be loopback. Check the actual listener, not forwarded
// headers, and reject arbitrary names even if they resolve to loopback.
func localWebOrigin(r *http.Request) bool {
	local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	if !ok || !local.IP.IsLoopback() || len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != "http://"+r.Host {
		return false
	}
	remote, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(remote).IsLoopback() {
		return false
	}
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil && local.Port == 80 {
		host, port = r.Host, "80"
		if host == "[::1]" {
			host = "::1"
		}
	}
	return port == strconv.Itoa(local.Port) && (host == "localhost" || local.IP.Equal(net.ParseIP(host)))
}
