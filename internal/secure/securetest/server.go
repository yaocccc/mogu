// Package securetest connects fake RPC servers to the real encrypted transport.
package securetest

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/coder/websocket"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/secure"
)

// Accept requires the encrypted subprotocol and a proof of one of the supplied
// credentials. The test server must not accept a credential in the upgrade.
func Accept(w http.ResponseWriter, r *http.Request, credentials ...string) (*secure.Conn, error) {
	if r.Header.Get("Authorization") != "" || r.Header.Get("Sec-WebSocket-Protocol") != proto.WSSubprotocol+","+proto.RPCSubprotocol {
		http.Error(w, "unexpected upgrade", http.StatusBadRequest)
		return nil, errors.New("unexpected upgrade")
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{proto.WSSubprotocol}})
	if err != nil {
		return nil, err
	}
	hashes := make([][32]byte, len(credentials))
	for i, credential := range credentials {
		hashes[i] = sha256.Sum256([]byte(credential))
	}
	conn, _, err := secure.Server(r.Context(), ws, hashes, 16<<20)
	return conn, err
}

func Read(ctx context.Context, c *secure.Conn, v any) error {
	_, data, err := c.Read(ctx)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func Write(ctx context.Context, c *secure.Conn, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.Write(ctx, websocket.MessageText, data)
}
