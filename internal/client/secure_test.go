package client

import (
	"bytes"
	"context"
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

func TestRemoteRequiresEncryptedHandshake(t *testing.T) {
	t.Parallel()
	for _, path := range []string{proto.WSPath, proto.PairPath} {
		modes := []string{"no-subprotocol", "plaintext", "cancel"}
		if path == proto.WSPath {
			modes = append(modes, "rpc-instead-of-noise")
		}
		for _, mode := range modes {
			t.Run(path+"/"+mode, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				var hits atomic.Int32
				closed := make(chan struct{})
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if hits.Add(1) != 1 {
						http.Error(w, "unexpected fallback", http.StatusForbidden)
						return
					}
					defer close(closed)
					want := "mogu.noise.v1"
					if path == proto.WSPath {
						want += ",mogu.rpc.v10"
					}
					if r.URL.Path != path || r.Header.Get("Authorization") != "" || r.Header.Get("Sec-WebSocket-Protocol") != want {
						t.Error("unexpected upgrade")
						return
					}
					var opts websocket.AcceptOptions
					switch mode {
					case "rpc-instead-of-noise":
						opts.Subprotocols = []string{proto.RPCSubprotocol}
					case "plaintext", "cancel":
						opts.Subprotocols = []string{proto.WSSubprotocol}
					}
					ws, err := websocket.Accept(w, r, &opts)
					if err != nil {
						t.Error(err)
						return
					}
					defer ws.CloseNow()
					if mode == "plaintext" || mode == "cancel" {
						kind, data, err := ws.Read(r.Context())
						if err != nil || kind != websocket.MessageBinary || bytes.Contains(data, []byte(testCredential)) || bytes.Contains(data, []byte(testInvite)) {
							t.Error("invalid or leaking first message")
							return
						}
						if mode == "cancel" {
							cancel()
						} else {
							_ = ws.Write(r.Context(), websocket.MessageText, []byte("SERVER-SECRET"))
						}
					}
					if _, _, err := ws.Read(r.Context()); err == nil {
						t.Error("sent data on an unauthenticated connection")
					}
				}))
				defer srv.Close()
				addr := "ws" + strings.TrimPrefix(srv.URL, "http")
				var err error
				if path == proto.WSPath {
					_, err = Dial(ctx, addr, testCredential)
				} else {
					_, err = PairDaemon(ctx, addr, testInvite, "", func(string) { t.Error("unauthenticated check code") })
				}
				require.That(t, err != nil && !strings.Contains(err.Error(), testCredential), "expected sanitized error")
				noSecret(t, err)
				if mode == "cancel" {
					require.That(t, errors.Is(err, context.Canceled), err)
				}
				require.That(t, hits.Load() == 1 && !errors.Is(err, context.DeadlineExceeded), "unexpected fallback or timeout")
				select {
				case <-closed:
				case <-time.After(time.Second):
					t.Fatal("handshake left the connection open")
				}
			})
		}
	}
}

func TestEncryptedLargeRPC(t *testing.T) {
	t.Parallel()
	addr := server(t, func(ctx context.Context, c *secure.Conn) {
		var f proto.Frame
		if securetest.Read(ctx, c, &f) == nil {
			_ = securetest.Write(ctx, c, proto.Frame{ID: f.ID, Result: f.Params})
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, addr, "mogu_dev_clientTestCredential0001")
	require.NoError(t, err)
	defer c.Close()
	want := strings.Repeat("加密", 40000)
	var got string
	require.NoError(t, c.Call(ctx, "echo", want, &got))
	require.That(t, got == want, "fragmented RPC mismatch")
}
