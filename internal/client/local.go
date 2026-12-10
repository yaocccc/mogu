package client

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/proto"
)

// ErrNoLocalSocket reports a discovery record without a private socket: the
// running mogud predates the local channel. The client never falls back to
// TCP with the private credential.
var ErrNoLocalSocket = errors.New("the running mogud has no private local socket; restart it with the current version")

// DialLocal connects to this machine's daemon through its private Unix
// socket. address is the daemon's public WebSocket URL, kept for display by
// Client.URL(); no TCP connection is made, no proxy is consulted and no
// redirect is followed. The credential travels only over the socket.
func DialLocal(ctx context.Context, address, token, socket string) (*Client, error) {
	if socket == "" || !filepath.IsAbs(socket) {
		return nil, ErrNoLocalSocket
	}
	public, err := url.Parse(address)
	if err != nil || public.Host == "" || (public.Scheme != "ws" && public.Scheme != "wss") || public.User != nil || public.RawQuery != "" || public.Fragment != "" {
		return nil, errDaemonURL
	}
	if public.Path == "" || public.Path == "/" {
		public.Path = proto.WSPath
	}
	var d net.Dialer
	hc := &http.Client{
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return d.DialContext(ctx, "unix", socket)
			},
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	// The socket carries plain HTTP; the host name is never resolved.
	c, _, err := dialWith(ctx, "ws://localhost"+proto.WSPath, token, hc)
	if err != nil {
		return nil, err
	}
	c.url = public.String()
	return c, nil
}
