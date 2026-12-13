package secure

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yaocccc/mogu/internal/proto"
)

const (
	device = "mogu_dev_fakeDeviceCredentialForSecureChannelTests"
	pin    = "0012345"
)

func sockets(t *testing.T, protocol string) (context.Context, *websocket.Conn, *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	accepted := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{protocol}})
		if err != nil {
			t.Error(err)
		}
		accepted <- ws
	}))
	t.Cleanup(srv.Close)
	a, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), &websocket.DialOptions{Subprotocols: []string{protocol}})
	if err != nil {
		t.Fatal(err)
	}
	b := <-accepted
	t.Cleanup(func() { a.CloseNow(); b.CloseNow() })
	return ctx, a, b
}

func connected(t *testing.T, pairing bool, limit int64) (context.Context, *Conn, *Conn) {
	t.Helper()
	ctx, a, b := sockets(t, proto.WSSubprotocol)
	peer := make(chan *Conn)
	go func() {
		var c *Conn
		var err error
		if pairing {
			c, err = PairServer(ctx, b, func() ([32]byte, bool) { return sha256.Sum256([]byte(pin)), true }, limit)
		} else {
			var token string
			v := sha256.Sum256([]byte(device))
			c, token, err = Server(ctx, b, [][32]byte{{1}, v, {2}}, limit)
			if token != device {
				t.Error("server did not verify the original credential")
			}
		}
		if err != nil {
			t.Error(err)
		}
		peer <- c
	}()
	var c *Conn
	var err error
	if pairing {
		c, err = PairClient(ctx, a, pin, limit)
	} else {
		c, err = Client(ctx, a, device, limit)
	}
	s := <-peer
	if err != nil || s == nil {
		t.Fatalf("handshake failed: %v", err)
	}
	return ctx, c, s
}

func TestRoundTrip(t *testing.T) {
	for _, pairing := range []bool{false, true} {
		ctx, c, s := connected(t, pairing, 2*maxPart+1)
		for _, n := range []int{1, maxPart - 1, maxPart, maxPart + 1, 2 * maxPart, 2*maxPart + 1} {
			// Include fragment boundaries in the middle of a UTF-8 sequence.
			want := bytes.Repeat([]byte{'a'}, n)
			if n > maxPart {
				copy(want[maxPart-2:], "中")
			}
			for _, pair := range [][2]*Conn{{c, s}, {s, c}} {
				from, to := pair[0], pair[1]
				data := bytes.Clone(want)
				written := make(chan error, 1)
				go func() { written <- from.Write(ctx, websocket.MessageText, data) }()
				kind, got, err := to.Read(ctx)
				if writeErr := <-written; err != nil || writeErr != nil || kind != websocket.MessageText || !bytes.Equal(got, want) || !bytes.Equal(data, want) {
					t.Fatalf("pairing=%v size=%d read=%v write=%v received=%d", pairing, n, err, writeErr, len(got))
				}
			}
		}
	}
}

func TestInvalidRecordsTerminateConnection(t *testing.T) {
	for _, tc := range []string{"plain", "tamper", "replay", "out of order", "truncated", "short continuation", "bad flag", "empty", "overflow", "oversize record"} {
		t.Run(tc, func(t *testing.T) {
			ctx, c, s := connected(t, false, maxPart+1)
			seal := func(part []byte) []byte {
				packet, err := c.send.Encrypt(nil, nil, part)
				if err != nil {
					t.Fatal(err)
				}
				return packet
			}
			send := func(data []byte) {
				if err := c.ws.Write(ctx, websocket.MessageBinary, data); err != nil {
					t.Fatal(err)
				}
			}
			data := []byte{0, 'a'}
			switch tc {
			case "plain":
				if err := c.ws.Write(ctx, websocket.MessageText, []byte(`{"method":"daemon.info"}`)); err != nil {
					t.Fatal(err)
				}
			case "tamper":
				packet := seal(data)
				packet[0] ^= 1
				send(packet)
			case "replay":
				packet := seal(data)
				send(packet)
				if _, _, err := s.Read(ctx); err != nil {
					t.Fatal(err)
				}
				send(packet)
			case "out of order":
				seal(data)
				send(seal(data))
			case "truncated", "overflow":
				send(seal(append([]byte{1}, make([]byte, maxPart)...)))
				if tc == "truncated" {
					c.CloseNow()
				} else {
					send(seal([]byte{0, 'x', 'y'}))
				}
			case "short continuation":
				send(seal([]byte{1, 'x'}))
			case "bad flag":
				send(seal([]byte{2, 'x'}))
			case "empty":
				send(seal([]byte{0}))
			case "oversize record":
				send(seal(make([]byte, maxPart+2)))
			}
			if _, part, err := s.Read(ctx); !errors.Is(err, errChannel) || part != nil {
				t.Fatalf("accepted invalid record or returned partial data (%d): %v", len(part), err)
			}
			if s.Write(ctx, websocket.MessageText, data) == nil {
				t.Fatal("wrote after terminal error")
			}
		})
	}
}

func TestDeviceHandshakeRefusals(t *testing.T) {
	t.Run("wrong credential", func(t *testing.T) {
		ctx, a, b := sockets(t, proto.WSSubprotocol)
		done := make(chan error)
		go func() { _, _, err := Server(ctx, b, [][32]byte{{}}, 100); done <- err }()
		if _, err := Client(ctx, a, device, 100); !errors.Is(err, ErrUnauthorized) || !errors.Is(<-done, ErrUnauthorized) {
			t.Fatalf("missing unauthorized response: %v", err)
		}
	})
	t.Run("no close acknowledgement", func(t *testing.T) {
		ctx, a, b := sockets(t, proto.WSSubprotocol)
		if err := a.Write(ctx, websocket.MessageBinary, make([]byte, 64+noiseSize)); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		_, _, err := Server(ctx, b, nil, 100)
		if !errors.Is(err, ErrUnauthorized) || time.Since(start) > time.Second {
			t.Fatal("stalled on rejected device")
		}
	})
	t.Run("no downgrade", func(t *testing.T) {
		ctx, a, b := sockets(t, "mogu.v1")
		if _, err := Client(ctx, a, device, 100); err == nil {
			t.Fatal("accepted old subprotocol")
		}
		if _, _, err := b.Read(ctx); err == nil {
			t.Fatal("sent data over the wrong protocol")
		}
	})
	t.Run("untrusted close reason", func(t *testing.T) {
		ctx, a, b := sockets(t, proto.WSSubprotocol)
		done := make(chan error)
		go func() { _, err := Client(ctx, a, device, 100); done <- err }()
		kind, data, err := b.Read(ctx)
		if err != nil || kind != websocket.MessageBinary || len(data) != 64+noiseSize || bytes.Contains(data, []byte(device)) {
			t.Fatal("invalid first device message")
		}
		_ = b.Close(websocket.StatusInternalError, device)
		if err := <-done; err != errChannel {
			t.Fatal("propagated peer-controlled error")
		}
	})
}

func TestDeviceProofRequired(t *testing.T) {
	for _, tc := range []string{"bad PSK", "hash only", "long proof"} {
		t.Run(tc, func(t *testing.T) {
			ctx, a, b := sockets(t, proto.WSSubprotocol)
			v := sha256.Sum256([]byte(device))
			done := make(chan bool, 1)
			go func() {
				c, cred, err := Server(ctx, b, [][32]byte{v}, 1<<20)
				done <- err != nil && c == nil && cred == ""
			}()
			nonce := make([]byte, 32)
			prefix := append(nonce, derive(v, lookup, nonce)...)
			psk := derive(v, key, nonce)
			if tc == "bad PSK" {
				psk[0] ^= 1
			}
			c, err := initiate(ctx, a, psk, append([]byte(wsDomain), prefix...), prefix, 100)
			if tc == "bad PSK" {
				if err == nil {
					t.Fatal("accepted bad PSK")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				proof := v[:]
				if tc == "long proof" {
					proof = make([]byte, maxCredential+1)
				}
				if err := c.Write(ctx, websocket.MessageText, proof); err != nil {
					t.Fatal(err)
				}
			}
			if !<-done || ctx.Err() != nil {
				t.Fatal("missing proof did not immediately fail closed")
			}
		})
	}
}

func TestClientWaitsForAuthenticatedServerAndAck(t *testing.T) {
	for _, tc := range []string{"fake server", "wrong ack", "oversize ack"} {
		t.Run(tc, func(t *testing.T) {
			ctx, a, b := sockets(t, proto.WSSubprotocol)
			done := make(chan error, 1)
			go func() { _, err := Client(ctx, a, device, 4096); done <- err }()
			packet, err := readFixed(ctx, b, 64+noiseSize, false)
			if err != nil {
				t.Fatal(err)
			}
			if tc == "fake server" {
				if err := b.Write(ctx, websocket.MessageBinary, make([]byte, noiseSize)); err != nil {
					t.Fatal(err)
				}
				if _, _, err := b.Read(ctx); err == nil {
					t.Fatal("client sent proof before authenticating server")
				}
			} else {
				v := sha256.Sum256([]byte(device))
				c, err := respond(ctx, b, derive(v, key, packet[:32]), append([]byte(wsDomain), packet[:64]...), packet[64:], maxCredential)
				if err != nil {
					t.Fatal(err)
				}
				if _, proof, err := c.Read(ctx); err != nil || string(proof) != device {
					t.Fatal("missing proof after handshake")
				}
				ack := "no"
				if tc == "oversize ack" {
					ack = "ok!"
				}
				if err := c.Write(ctx, websocket.MessageText, []byte(ack)); err != nil {
					t.Fatal(err)
				}
			}
			if err := <-done; err != errChannel {
				t.Fatalf("client failed to reject untrusted reply: %v", err)
			}
		})
	}
}

func TestPairAttemptBudget(t *testing.T) {
	for _, tc := range []string{"wrong PIN", "invalid element", "no budget", "short", "plaintext"} {
		t.Run(tc, func(t *testing.T) {
			ctx, a, b := sockets(t, proto.WSSubprotocol)
			done := make(chan int, 1)
			go func() {
				n := 0
				_, err := PairServer(ctx, b, func() ([32]byte, bool) { n++; return sha256.Sum256([]byte(pin)), tc != "no budget" }, 1024)
				if err == nil {
					t.Error("accepted invalid pairing")
				}
				done <- n
			}()
			want := 1
			switch tc {
			case "wrong PIN", "no budget":
				if _, err := PairClient(ctx, a, "1000000", 4096); err == nil {
					t.Fatal("paired with wrong PIN")
				}
			case "invalid element":
				if err := a.Write(ctx, websocket.MessageBinary, make([]byte, 48)); err != nil {
					t.Fatal(err)
				}
			case "short", "plaintext":
				want = 0
				kind, size := websocket.MessageBinary, 47
				if tc == "plaintext" {
					kind, size = websocket.MessageText, 48
				}
				if err := a.Write(ctx, kind, make([]byte, size)); err != nil {
					t.Fatal(err)
				}
			}
			if n := <-done; n != want || ctx.Err() != nil {
				t.Fatalf("charged %d trials, want %d (%v)", n, want, ctx.Err())
			}
		})
	}
}
