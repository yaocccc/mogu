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

	"github.com/yaocccc/mogu/internal/require"
)

const (
	device = "mogu_dev_fakeDeviceCredentialForSecureChannelTests"
	pin    = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmn-_0"
)

func sockets(t testing.TB, protocol string) (context.Context, *websocket.Conn, *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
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
	require.NoError(t, err)
	b := <-accepted
	t.Cleanup(func() { a.CloseNow(); b.CloseNow() })
	return ctx, a, b
}

func connected(t testing.TB, pairing bool, limit int64) (context.Context, *Conn, *Conn) {
	t.Helper()
	ctx, a, b := sockets(t, proto.WSSubprotocol)
	peer := make(chan *Conn)
	go func() {
		var c *Conn
		var err error
		if pairing {
			c, err = PairServer(ctx, b, func() ([32]byte, bool) { return [32]byte(proto.DecodePairInvite(pin)), true }, limit)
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
	require.Thatf(t, err == nil && s != nil, "handshake failed: %v", err)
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
				writeErr := <-written
				require.Thatf(t, err == nil && writeErr == nil && kind == websocket.MessageText && bytes.Equal(got, want) && bytes.Equal(data, want), "pairing=%v size=%d read=%v write=%v received=%d", pairing, n, err, writeErr, len(got))
			}
		}
	}
}

func TestReadDoesNotAliasReusableBuffer(t *testing.T) {
	ctx, c, s := connected(t, false, 2*maxPart+1)
	msgs := [][]byte{
		bytes.Repeat([]byte("A"), 256),
		bytes.Repeat([]byte("B"), 256),
		bytes.Repeat([]byte("C"), maxPart+17),
		bytes.Repeat([]byte("D"), maxPart+17),
	}
	var got [][]byte
	for _, want := range msgs {
		written := make(chan error, 1)
		go func() { written <- c.Write(ctx, websocket.MessageText, want) }()
		kind, data, err := s.Read(ctx)
		require.NoError(t, err)
		require.NoError(t, <-written)
		require.That(t, kind == websocket.MessageText && bytes.Equal(data, want), "unexpected payload")
		got = append(got, data)
	}
	for i, want := range msgs {
		require.Thatf(t, bytes.Equal(got[i], want), "message %d overwritten by subsequent read", i)
	}
	// Mutating an earlier returned slice must not affect subsequent reads.
	got[0][0] = '!'
	next := bytes.Repeat([]byte("E"), 256)
	written := make(chan error, 1)
	go func() { written <- c.Write(ctx, websocket.MessageText, next) }()
	_, data, err := s.Read(ctx)
	require.NoError(t, err)
	require.NoError(t, <-written)
	require.That(t, bytes.Equal(data, next), "mutated caller slice corrupted next read")
}

func TestInvalidRecordsTerminateConnection(t *testing.T) {
	for _, tc := range []string{"plain", "tamper", "replay", "out of order", "truncated", "short continuation", "bad flag", "empty", "overflow", "oversize record"} {
		t.Run(tc, func(t *testing.T) {
			ctx, c, s := connected(t, false, maxPart+1)
			seal := func(part []byte) []byte {
				packet, err := c.send.Encrypt(nil, nil, part)
				require.NoError(t, err)
				return packet
			}
			send := func(data []byte) {
				require.NoError(t, c.ws.Write(ctx, websocket.MessageBinary, data))
			}
			data := []byte{0, 'a'}
			switch tc {
			case "plain":
				require.NoError(t, c.ws.Write(ctx, websocket.MessageText, []byte(`{"method":"daemon.info"}`)))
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
			require.That(t, s.Write(ctx, websocket.MessageText, data) != nil, "wrote after terminal error")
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
		require.NoError(t, a.Write(ctx, websocket.MessageBinary, make([]byte, 64+noiseSize)))
		start := time.Now()
		_, _, err := Server(ctx, b, nil, 100)
		require.That(t, errors.Is(err, ErrUnauthorized) && time.Since(start) <= time.Second, "stalled on rejected device")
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
		require.That(t, err == nil && kind == websocket.MessageBinary && len(data) == 64+noiseSize && !bytes.Contains(data, []byte(device)), "invalid first device message")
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
				require.That(t, err != nil, "accepted bad PSK")
			} else {
				require.NoError(t, err)
				proof := v[:]
				if tc == "long proof" {
					proof = make([]byte, maxCredential+1)
				}
				require.NoError(t, c.Write(ctx, websocket.MessageText, proof))
			}
			require.That(t, <-done && ctx.Err() == nil, "missing proof did not immediately fail closed")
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
			require.NoError(t, err)
			if tc == "fake server" {
				require.NoError(t, b.Write(ctx, websocket.MessageBinary, make([]byte, noiseSize)))
				if _, _, err := b.Read(ctx); err == nil {
					t.Fatal("client sent proof before authenticating server")
				}
			} else {
				v := sha256.Sum256([]byte(device))
				c, err := respond(ctx, b, derive(v, key, packet[:32]), append([]byte(wsDomain), packet[:64]...), packet[64:], maxCredential)
				require.NoError(t, err)
				if _, proof, err := c.Read(ctx); err != nil || string(proof) != device {
					t.Fatal("missing proof after handshake")
				}
				ack := "no"
				if tc == "oversize ack" {
					ack = "ok!"
				}
				require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(ack)))
			}
			if err := <-done; err != errChannel {
				t.Fatalf("client failed to reject untrusted reply: %v", err)
			}
		})
	}
}

func TestPairAttemptBudget(t *testing.T) {
	for _, tc := range []string{"wrong invite", "invalid handshake", "no budget", "short", "plaintext"} {
		t.Run(tc, func(t *testing.T) {
			ctx, a, b := sockets(t, proto.WSSubprotocol)
			done := make(chan int, 1)
			go func() {
				n := 0
				_, err := PairServer(ctx, b, func() ([32]byte, bool) { n++; return [32]byte(proto.DecodePairInvite(pin)), tc != "no budget" }, 1024)
				if err == nil {
					t.Error("accepted invalid pairing")
				}
				done <- n
			}()
			want := 1
			switch tc {
			case "wrong invite", "no budget":
				invite := pin
				if tc == "wrong invite" {
					invite = "B" + pin[1:]
				}
				if _, err := PairClient(ctx, a, invite, 4096); err == nil {
					t.Fatal("unexpected successful pairing")
				}
			case "invalid handshake":
				require.NoError(t, a.Write(ctx, websocket.MessageBinary, make([]byte, 48)))
			case "short", "plaintext":
				want = 0
				kind, size := websocket.MessageBinary, 47
				if tc == "plaintext" {
					kind, size = websocket.MessageText, 48
				}
				require.NoError(t, a.Write(ctx, kind, make([]byte, size)))
			}
			if n := <-done; n != want || ctx.Err() != nil {
				t.Fatalf("charged %d trials, want %d (%v)", n, want, ctx.Err())
			}
		})
	}
}
