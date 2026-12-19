package client

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"

	"github.com/coder/websocket"
	"github.com/yaocccc/mogu/internal/endpoint"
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
	public, err := websocketAddress(address)
	if err != nil {
		return nil, err
	}
	// The socket carries plain HTTP; the host name is never resolved.
	ws, err := upgrade(ctx, "ws://localhost"+proto.WSPath, &websocket.DialOptions{
		HTTPClient:   endpoint.UnixClient(socket),
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + token}},
		Subprotocols: []string{proto.RPCSubprotocol},
	})
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(readLimit)
	return newClient(ws, public), nil
}
