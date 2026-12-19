package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/flynn/noise"
)

const testCredential = "mogu_dev_exampleTestCredential0001"

// respond is a test responder for the daemon side of the device handshake.
// mode alters it: "ok", "unknown" (4401), "wrongkey", "plaintext".
func respond(t *testing.T, mode string, echo func(*secureConn)) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || strings.Contains(r.Header.Get("Sec-WebSocket-Protocol"), "mogu_dev_") {
			t.Error("credential sent in the HTTP upgrade")
		}
		if r.Header.Get("Sec-WebSocket-Protocol") != "mogu.noise.v1,mogu.rpc.v2" {
			t.Error("expected Noise followed by RPC v2")
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{subprotocol}})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx := r.Context()
		_, first, err := ws.Read(ctx)
		if err != nil || len(first) != 64+noiseSize {
			t.Error("bad first message")
			return
		}
		nonce, tag := first[:32], first[32:64]
		v := sha256.Sum256([]byte(testCredential))
		if mode == "unknown" || !bytes.Equal(tag, mac(v, subprotocol+"/lookup", nonce)) {
			_ = ws.Close(unauthorized, "attacker-controlled reason")
			return
		}
		psk := mac(v, subprotocol+"/key", nonce)
		if mode == "wrongkey" {
			psk = make([]byte, 32)
		}
		hs, _ := noise.NewHandshakeState(noise.Config{
			CipherSuite:  noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256),
			Pattern:      noise.HandshakeNN,
			PresharedKey: psk,
			Prologue:     append([]byte(subprotocol+"/ws"), first[:64]...),
		})
		if _, _, _, err := hs.ReadMessage(nil, first[64:]); err != nil && mode != "wrongkey" {
			t.Error(err)
			return
		}
		if mode == "plaintext" {
			_ = ws.Write(ctx, websocket.MessageText, []byte(`{"id":1,"result":{}}`))
			return
		}
		second, recv, send, err := hs.WriteMessage(nil, nil)
		if err != nil || ws.Write(ctx, websocket.MessageBinary, second) != nil {
			return
		}
		c := &secureConn{ws: ws, send: send, recv: recv}
		got, err := c.readLimit(ctx, maxCredential)
		if err != nil || string(got) != testCredential || c.write(ctx, []byte("ok")) != nil {
			t.Error("credential proof failed")
			return
		}
		echo(c)
	}))
}

func dialTest(t *testing.T, srv *httptest.Server) (*secureConn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), &websocket.DialOptions{Subprotocols: []string{subprotocol, "mogu.rpc.v2"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.CloseNow() })
	return handshake(ctx, ws, testCredential)
}

func TestSecureRoundTrip(t *testing.T) {
	srv := respond(t, "ok", func(c *secureConn) {
		msg, err := c.read(context.Background())
		if err == nil {
			_ = c.write(context.Background(), msg)
		}
	})
	defer srv.Close()
	c, err := dialTest(t, srv)
	if err != nil {
		t.Fatal(err)
	}
	// Spans several records, including an exactly full non-final one.
	want := bytes.Repeat([]byte("x"), 2*maxPart+7)
	if err := c.write(context.Background(), want); err != nil {
		t.Fatal(err)
	}
	got, err := c.read(context.Background())
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("echo mismatch: %d bytes, %v", len(got), err)
	}
}

func TestUntrustedTerminalOutput(t *testing.T) {
	for _, failed := range []bool{false, true} {
		srv := respond(t, "ok", func(c *secureConn) {
			for _, frame := range []string{
				`{"id":1,"result":{"protocol":2,"version":"1\u001b[2J","hostname":"host\rname"}}`,
				`{"id":2,"result":{"sessions":[{"session":"handle","logicalId":"logical\u0007","title":"标题\u001b]0;bad\u0007","status":"ok\n","cwd":"/p\u202eath"}]}}`,
			} {
				if _, err := c.read(t.Context()); err != nil {
					return
				}
				if failed {
					frame = `{"id":1,"error":{"code":"bad\r","message":"error\u001b[2J\n"}}`
				}
				if err := c.write(t.Context(), []byte(frame)); err != nil {
					return
				}
				if failed {
					return
				}
			}
			_, _ = c.read(t.Context()) // respond to the normal close frame
		})
		t.Setenv("MOGU_URL", "ws"+strings.TrimPrefix(srv.URL, "http"))
		t.Setenv("MOGU_TOKEN", testCredential)
		t.Setenv("MOGU_OPERATION_ID", "")
		t.Setenv("MOGU_PROMPT", "")
		t.Setenv("MOGU_ROUTE_ID", "")
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		old := os.Stdout
		os.Stdout = w
		err = run()
		os.Stdout = old
		w.Close()
		data, readErr := io.ReadAll(r)
		r.Close()
		srv.Close()
		if readErr != nil || (err != nil) != failed {
			t.Fatalf("read=%v run=%v", readErr, err)
		}
		out := string(data)
		if failed {
			out = err.Error()
		}
		if strings.ContainsAny(out, "\r\a\x1b\u202e") || failed && (strings.Contains(out, "\n") || !strings.Contains(out, "error")) ||
			!failed && (strings.Count(out, "\n") != 3 || !strings.Contains(out, "标题") || !strings.Contains(out, "logical") || strings.Contains(out, "handle")) {
			t.Errorf("unsafe or incomplete terminal output %q", out)
		}
	}
}

func TestSecureRefusals(t *testing.T) {
	for _, mode := range []string{"unknown", "wrongkey", "plaintext"} {
		t.Run(mode, func(t *testing.T) {
			srv := respond(t, mode, func(*secureConn) {})
			defer srv.Close()
			_, err := dialTest(t, srv)
			if err == nil || strings.Contains(err.Error(), "attacker") || strings.Contains(err.Error(), testCredential) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}
