package secure

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"strings"
	"time"

	"filippo.io/cpace"
	"github.com/coder/websocket"
	"github.com/flynn/noise"
	"github.com/yaocccc/mogu/internal/proto"
)

const (
	wsDomain   = proto.WSSubprotocol + "/ws"
	pairDomain = proto.WSSubprotocol + "/pair"
	lookup     = proto.WSSubprotocol + "/lookup"
	key        = proto.WSSubprotocol + "/key"

	unauthorized  = websocket.StatusCode(4401)
	maxCredential = 256

	// Each NNpsk0 handshake message has an ephemeral key and an authenticated
	// empty payload. In particular, the first message never carries 0-RTT data.
	noiseSize = 32 + 16
)

// ErrUnauthorized means the server did not recognize this device. A close
// code is not authenticated: never use it to downgrade or erase credentials.
var ErrUnauthorized = errors.New("unrecognized device credential")

func readFixed(ctx context.Context, ws *websocket.Conn, size int, deviceReply bool) ([]byte, error) {
	ws.SetReadLimit(int64(size))
	kind, data, err := ws.Read(ctx)
	if err != nil || kind != websocket.MessageBinary || len(data) != size {
		if deviceReply && websocket.CloseStatus(err) == unauthorized {
			_ = ws.CloseNow()
			return nil, ErrUnauthorized
		}
		return nil, fail(ctx, ws)
	}
	return data, nil
}

func handshake(initiator bool, psk, prologue []byte) (*noise.HandshakeState, error) {
	return noise.NewHandshakeState(noise.Config{
		CipherSuite:           noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256),
		Pattern:               noise.HandshakeNN,
		PresharedKeyPlacement: 0,
		PresharedKey:          psk,
		Initiator:             initiator,
		Prologue:              prologue,
	})
}

func initiate(ctx context.Context, ws *websocket.Conn, psk, prologue, prefix []byte, limit int64) (*Conn, error) {
	h, err := handshake(true, psk, prologue)
	if err != nil {
		return nil, fail(ctx, ws)
	}
	first, _, _, err := h.WriteMessage(prefix, nil)
	if err != nil || ws.Write(ctx, websocket.MessageBinary, first) != nil {
		return nil, fail(ctx, ws)
	}
	second, err := readFixed(ctx, ws, noiseSize, len(prefix) != 0)
	if err != nil {
		return nil, err
	}
	_, send, recv, err := h.ReadMessage(nil, second)
	if err != nil {
		return nil, fail(ctx, ws)
	}
	return &Conn{ws: ws, send: send, recv: recv, limit: limit}, nil
}

func respond(ctx context.Context, ws *websocket.Conn, psk, prologue, first []byte, limit int64) (*Conn, error) {
	h, err := handshake(false, psk, prologue)
	if err != nil {
		return nil, fail(ctx, ws)
	}
	if _, _, _, err := h.ReadMessage(nil, first); err != nil {
		return nil, fail(ctx, ws)
	}
	second, recv, send, err := h.WriteMessage(nil, nil)
	if err != nil || ws.Write(ctx, websocket.MessageBinary, second) != nil {
		return nil, fail(ctx, ws)
	}
	return &Conn{ws: ws, send: send, recv: recv, limit: limit}, nil
}

func derive(verifier [32]byte, label string, nonce []byte) []byte {
	mac := hmac.New(sha256.New, verifier[:])
	mac.Write([]byte(label))
	mac.Write(nonce)
	return mac.Sum(nil)
}

// Client authenticates a previously paired device without sending a bearer
// credential in HTTP. ctx bounds setup only; limit bounds incoming messages.
func Client(ctx context.Context, ws *websocket.Conn, credential string, limit int64) (*Conn, error) {
	if ws.Subprotocol() != proto.WSSubprotocol || limit <= 0 || len(credential) > maxCredential || !strings.HasPrefix(credential, proto.DeviceCredentialPrefix) {
		return nil, fail(ctx, ws)
	}
	v := sha256.Sum256([]byte(credential))
	nonce := make([]byte, 32)
	rand.Read(nonce)
	header := append(nonce, derive(v, lookup, nonce)...)
	c, err := initiate(ctx, ws, derive(v, key, nonce), append([]byte(wsDomain), header...), header, limit)
	if err != nil {
		return nil, err
	}
	if err := c.Write(ctx, websocket.MessageText, []byte(credential)); err != nil {
		return nil, err
	}
	ack, err := c.read(ctx, 2)
	if err != nil {
		return nil, err
	}
	if string(ack) != "ok" {
		return nil, fail(ctx, ws)
	}
	return c, nil
}

// Server establishes a channel using a snapshot of paired credential hashes.
// The caller must recheck the returned credential against the current device
// registry before admitting the connection, including concurrent revocations.
// The stored hashes authenticate the daemon to clients: protect them as secrets.
func Server(ctx context.Context, ws *websocket.Conn, hashes [][32]byte, limit int64) (*Conn, string, error) {
	if ws.Subprotocol() != proto.WSSubprotocol || limit <= 0 {
		return nil, "", fail(ctx, ws)
	}
	packet, err := readFixed(ctx, ws, 64+noiseSize, false)
	if err != nil {
		return nil, "", err
	}
	nonce, tag := packet[:32], packet[32:64]
	var v [32]byte
	found := 0
	for _, candidate := range hashes {
		match := subtle.ConstantTimeCompare(tag, derive(candidate, lookup, nonce))
		subtle.ConstantTimeCopy(match, v[:], candidate[:])
		found |= match
	}
	if found == 0 {
		// Close alone waits for the peer's reply. Stop reading on a short
		// deadline even if an unauthenticated peer withholds its close frame.
		grace, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		stop := context.AfterFunc(grace, func() { ws.CloseRead(grace) })
		_ = ws.Close(unauthorized, "")
		stop()
		cancel()
		return nil, "", ErrUnauthorized
	}
	c, err := respond(ctx, ws, derive(v, key, nonce), append([]byte(wsDomain), packet[:64]...), packet[64:], limit)
	if err != nil {
		return nil, "", err
	}
	// Knowledge of the stored verifier alone must not grant daemon access.
	credential, err := c.read(ctx, maxCredential)
	if err != nil {
		return nil, "", err
	}
	actual := sha256.Sum256(credential)
	if !hmac.Equal(actual[:], v[:]) || !strings.HasPrefix(string(credential), proto.DeviceCredentialPrefix) {
		return nil, "", fail(ctx, ws)
	}
	if err := c.Write(ctx, websocket.MessageText, []byte("ok")); err != nil {
		return nil, "", err
	}
	return c, string(credential), nil
}

func pairContext() *cpace.ContextInfo {
	return cpace.NewContextInfo("client", "daemon", []byte(pairDomain))
}

// PairClient uses CPace, not the low-entropy PIN itself, to key Noise.
// The caller sends the existing PairRequest only after this succeeds.
func PairClient(ctx context.Context, ws *websocket.Conn, pin string, limit int64) (*Conn, error) {
	if ws.Subprotocol() != proto.WSSubprotocol || limit <= 0 || len(pin) != 7 || strings.Trim(pin, "0123456789") != "" {
		return nil, fail(ctx, ws)
	}
	v := sha256.Sum256([]byte(pin))
	a, state, err := cpace.Start(string(v[:]), pairContext())
	if err != nil || ws.Write(ctx, websocket.MessageBinary, a) != nil {
		return nil, fail(ctx, ws)
	}
	b, err := readFixed(ctx, ws, 32, false)
	if err != nil {
		return nil, err
	}
	psk, err := state.Finish(b)
	if err != nil {
		return nil, fail(ctx, ws)
	}
	return initiate(ctx, ws, psk, append(append([]byte(pairDomain), a...), b...), nil, limit)
}

// PairServer charges one attempt before answering each full CPace initiation,
// even if the peer sends an invalid element or abandons the exchange. reserve
// must atomically spend a try on the same window that will accept PairRequest.
func PairServer(ctx context.Context, ws *websocket.Conn, reserve func() ([32]byte, bool), limit int64) (*Conn, error) {
	if ws.Subprotocol() != proto.WSSubprotocol || limit <= 0 || reserve == nil {
		return nil, fail(ctx, ws)
	}
	a, err := readFixed(ctx, ws, 48, false)
	if err != nil {
		return nil, err
	}
	v, ok := reserve()
	if !ok {
		return nil, fail(ctx, ws)
	}
	b, psk, err := cpace.Exchange(string(v[:]), pairContext(), a)
	if err != nil || ws.Write(ctx, websocket.MessageBinary, b) != nil {
		return nil, fail(ctx, ws)
	}
	first, err := readFixed(ctx, ws, noiseSize, false)
	if err != nil {
		return nil, err
	}
	return respond(ctx, ws, psk, append(append([]byte(pairDomain), a...), b...), first, limit)
}
