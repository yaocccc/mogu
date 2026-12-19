// Command minimal-client is a complete Mogu client in one file. It speaks the
// protocol directly (see docs/protocol.md) and imports nothing from this
// module, only the standard library, a WebSocket library and a Noise library:
// any language with WebSocket, JSON and Noise support can do the same.
//
// It authenticates with a paired device credential (mogu_dev_…, issued by
// "mogud --pair"); the daemon's private token is never accepted over TCP.
// Every TCP connection uses the encrypted "mogu.noise.v1" transport (network
// auth version 2): the credential is never sent in HTTP headers, and the JSON
// protocol (version 2) runs inside Noise records. There is no plaintext
// fallback. Plain ws:// is still allowed only to a loopback address (an SSH
// tunnel); use wss:// otherwise. Redirects and proxy settings are ignored.
//
// By default this only lists live sessions. To create a session and submit
// once, set MOGU_ROUTE_ID (an available routeId from models.preview) and
// MOGU_PROMPT. For read-only recovery set MOGU_OPERATION_ID to the printed
// creation or submission ID instead; it takes precedence over send options.
//
//	MOGU_URL=wss://mogu.example.com/ws MOGU_TOKEN=mogu_dev_... go run ./examples/minimal-client
package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/flynn/noise"
)

// Encrypted transport (see "Network transport" in docs/protocol.md).
const (
	subprotocol   = "mogu.noise.v1"
	rpcProtocol   = "mogu.rpc.v2"
	noiseSize     = 32 + 16 // each handshake message: ephemeral key + empty payload tag
	overhead      = 1 + 16  // encrypted more-flag byte + AEAD tag
	maxPart       = noise.MaxMsgLen - overhead
	maxMessage    = 128 << 20 // snapshots and events can be large
	maxCredential = 256
	unauthorized  = websocket.StatusCode(4401)
)

var errChannel = errors.New("secure channel failed")

// secureConn carries whole JSON text messages in Noise records. Any failure
// is terminal; errors never quote peer-controlled text such as close reasons.
type secureConn struct {
	ws         *websocket.Conn
	send, recv *noise.CipherState
}

func mac(key [32]byte, label string, nonce []byte) []byte {
	h := hmac.New(sha256.New, key[:])
	h.Write([]byte(label))
	h.Write(nonce)
	return h.Sum(nil)
}

// handshake runs Noise_NNpsk0_25519_ChaChaPoly_SHA256 keyed from the device
// credential, then proves the credential itself inside the channel. The
// daemon finds the device by a one-time tag; it stores only SHA-256 hashes.
func handshake(ctx context.Context, ws *websocket.Conn, credential string) (*secureConn, error) {
	fail := func() error { _ = ws.CloseNow(); return errChannel }
	if ws.Subprotocol() != subprotocol {
		return nil, fail() // never fall back to plaintext
	}
	v := sha256.Sum256([]byte(credential))
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return nil, fail()
	}
	header := append(nonce, mac(v, subprotocol+"/lookup", nonce)...)
	hs, err := noise.NewHandshakeState(noise.Config{
		CipherSuite:  noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256),
		Pattern:      noise.HandshakeNN,
		PresharedKey: mac(v, subprotocol+"/key", nonce),
		Initiator:    true,
		Prologue:     append([]byte(subprotocol+"/ws"), header...),
	})
	if err != nil {
		return nil, fail()
	}
	first, _, _, err := hs.WriteMessage(header, nil) // nonce || tag || Noise message 1
	if err != nil || ws.Write(ctx, websocket.MessageBinary, first) != nil {
		return nil, fail()
	}
	ws.SetReadLimit(noiseSize)
	kind, second, err := ws.Read(ctx)
	if websocket.CloseStatus(err) == unauthorized {
		// Unauthenticated hint: do not delete the credential because of it.
		_ = ws.CloseNow()
		return nil, errors.New("the daemon did not recognize this device credential; pair again if it was revoked")
	}
	if err != nil || kind != websocket.MessageBinary || len(second) != noiseSize {
		return nil, fail()
	}
	_, send, recv, err := hs.ReadMessage(nil, second)
	if err != nil {
		return nil, fail() // wrong key: not the daemon that holds this device
	}
	c := &secureConn{ws: ws, send: send, recv: recv}
	if err := c.write(ctx, []byte(credential)); err != nil {
		return nil, err
	}
	if ack, err := c.readLimit(ctx, 2); err != nil || string(ack) != "ok" {
		return nil, fail()
	}
	return c, nil
}

func (c *secureConn) read(ctx context.Context) ([]byte, error) { return c.readLimit(ctx, maxMessage) }

// readLimit authenticates every record of one message before returning it.
// Each record decrypts to a flag (0 last, 1 more) and up to maxPart bytes;
// non-final records must be full.
func (c *secureConn) readLimit(ctx context.Context, remaining int64) ([]byte, error) {
	var out []byte
	for {
		c.ws.SetReadLimit(min(remaining, maxPart) + overhead)
		kind, record, err := c.ws.Read(ctx)
		if err != nil || kind != websocket.MessageBinary || len(record) <= overhead {
			_ = c.ws.CloseNow()
			return nil, errChannel
		}
		part, err := c.recv.Decrypt(record[:0], nil, record)
		if err != nil {
			_ = c.ws.CloseNow()
			return nil, errChannel
		}
		flag, data := part[0], part[1:]
		remaining -= int64(len(data))
		if remaining < 0 || flag > 1 || flag == 1 && (len(data) != maxPart || remaining == 0) {
			_ = c.ws.CloseNow()
			return nil, errChannel
		}
		out = append(out, data...)
		if flag == 0 {
			return out, nil
		}
	}
}

func (c *secureConn) write(ctx context.Context, data []byte) error {
	buf := make([]byte, 0, min(maxPart, len(data))+overhead)
	for len(data) > 0 {
		n := min(maxPart, len(data))
		flag := byte(0)
		if n < len(data) {
			flag = 1
		}
		record, err := c.send.Encrypt(nil, nil, append(append(buf[:0], flag), data[:n]...))
		if err != nil || c.ws.Write(ctx, websocket.MessageBinary, record) != nil {
			_ = c.ws.CloseNow()
			return errChannel
		}
		data = data[n:]
	}
	return nil
}

// frame is the protocol's single envelope for requests, responses and events.
type frame struct {
	ID     uint64          `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Event string `json:"event,omitempty"`
}

type conn struct {
	m    *secureConn
	next uint64
}

// Authentication does not make a title, path or diagnostic safe to print.
// Keep ordinary text intact and escape control bytes and formatting runes.
func terminal(s string) string {
	for _, r := range s {
		if r == utf8.RuneError || !strconv.IsPrint(r) {
			quoted := strconv.Quote(s)
			return quoted[1 : len(quoted)-1]
		}
	}
	return s
}

// call sends one request and waits for its response, skipping events
// (a real client would dispatch them; unknown events must be ignored).
func (c *conn) call(ctx context.Context, method string, params, result any) error {
	c.next++
	p, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req, err := json.Marshal(frame{ID: c.next, Method: method, Params: p})
	if err != nil {
		return err
	}
	if err := c.m.write(ctx, req); err != nil {
		return err
	}
	for {
		data, err := c.m.read(ctx)
		if err != nil {
			return err
		}
		var f frame
		if err := json.Unmarshal(data, &f); err != nil {
			return err
		}
		if f.Event != "" || f.ID != c.next {
			continue
		}
		if f.Error != nil {
			return fmt.Errorf("%s: %s (%s)", method, terminal(f.Error.Message), terminal(f.Error.Code))
		}
		return json.Unmarshal(f.Result, result)
	}
}

// checkTransport accepts wss://, or ws:// to a literal loopback address or
// localhost, without credentials, query or fragment in the URL. It reports
// whether the connection must stay on loopback (plain ws://).
func checkTransport(address string) (loopback bool, err error) {
	u, err := url.Parse(address)
	if err == nil && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" {
		switch u.Scheme {
		case "wss":
			return false, nil
		case "ws":
			host := u.Hostname()
			if strings.EqualFold(host, "localhost") {
				return true, nil
			}
			if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
				return true, nil
			}
		}
	}
	return false, errors.New("MOGU_URL must be wss://…, or ws:// to a loopback address (SSH tunnel), without query or fragment")
}

// httpClient never uses a proxy (which would carry a loopback or tunnel
// connection elsewhere) or follows a redirect. For plain ws:// the resolved
// peer must be loopback, so "localhost" cannot resolve to another host.
func httpClient(loopback bool) *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second}
	if loopback {
		d.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
				return errors.New("ws:// must connect to a loopback address")
			}
			return nil
		}
	}
	return &http.Client{
		Transport: &http.Transport{Proxy: nil, DialContext: d.DialContext, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("redirect refused")
		},
	}
}

func run() error {
	address, token := os.Getenv("MOGU_URL"), os.Getenv("MOGU_TOKEN")
	if address == "" || token == "" {
		return errors.New("set MOGU_URL (e.g. wss://mogu.example.com/ws) and MOGU_TOKEN (a paired device credential)")
	}
	loopback, err := checkTransport(address)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(token, "mogu_dev_") || len(token) > maxCredential {
		return errors.New("MOGU_TOKEN must be a paired device credential (mogu_dev_…); pair with mogud --pair")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// No credential in the upgrade request: it is proven inside Noise.
	ws, _, err := websocket.Dial(ctx, address, &websocket.DialOptions{
		HTTPClient:   httpClient(loopback),
		Subprotocols: []string{subprotocol, rpcProtocol},
	})
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	sc, err := handshake(ctx, ws, token)
	if err != nil {
		return err
	}
	c := &conn{m: sc}

	var info struct {
		Version    string `json:"version"`
		Protocol   int    `json:"protocol"`
		Hostname   string `json:"hostname"`
		DefaultCwd string `json:"defaultCwd"`
	}
	if err := c.call(ctx, "daemon.info", struct{}{}, &info); err != nil {
		return err
	}
	if info.Protocol != 2 {
		return fmt.Errorf("unsupported protocol %d", info.Protocol)
	}
	fmt.Printf("mogud %s on %s (protocol %d)\n", terminal(info.Version), terminal(info.Hostname), info.Protocol)

	if id := os.Getenv("MOGU_OPERATION_ID"); id != "" {
		var op receipt
		if err := c.call(ctx, "operations.get", map[string]string{"operationId": id}, &op); err != nil {
			return err
		}
		if err := op.show(id, ""); err != nil {
			return err
		}
	} else if text := os.Getenv("MOGU_PROMPT"); text != "" {
		if err := submit(ctx, c, info.DefaultCwd, os.Getenv("MOGU_ROUTE_ID"), text); err != nil {
			return err
		}
	}

	var live struct {
		Sessions []struct {
			LogicalID string `json:"logicalId"`
			Title     string `json:"title"`
			Status    string `json:"status"`
			Cwd       string `json:"cwd"`
		} `json:"sessions"`
	}
	if err := c.call(ctx, "sessions.live", struct{}{}, &live); err != nil {
		return err
	}
	fmt.Printf("%d running session(s)\n", len(live.Sessions))
	for _, s := range live.Sessions {
		fmt.Printf("  %s  %-8s %s  (%s)\n", terminal(s.LogicalID), terminal(s.Status), terminal(s.Title), terminal(s.Cwd))
	}
	return ws.Close(websocket.StatusNormalClosure, "")
}

// session.submit and operations.get return the same receipt. Even an
// unknown outcome is not permission to send again.
type receipt struct {
	ID        string `json:"operationId"`
	LogicalID string `json:"logicalId"`
	State     string `json:"state"`
	Reason    string `json:"reason"`
}

func (op receipt) show(id, logicalID string) error {
	if op.ID != id || op.State == "" || logicalID != "" && op.LogicalID != logicalID {
		return errors.New("invalid operation receipt")
	}
	fmt.Printf("Operation %q (logical session %q): %q reason=%q\n", op.ID, op.LogicalID, op.State, op.Reason)
	return nil
}

// Print each ID before the write so even a lost reply can be looked up.
// A persistent client should durably record these IDs before sending.
func submit(ctx context.Context, c *conn, cwd, route, text string) error {
	if route == "" || strings.TrimSpace(text) == "" {
		return errors.New("sending requires MOGU_ROUTE_ID and a nonempty MOGU_PROMPT")
	}
	creation := rand.Text()
	fmt.Printf("Create: MOGU_OPERATION_ID=%s\n", creation)
	type session struct {
		Handle           string `json:"session"`
		LogicalID        string `json:"logicalId"`
		SelectedRoute    string `json:"selectedRoute"`
		SelectionVersion uint64 `json:"selectionVersion"`
	}
	var opened struct {
		Session session `json:"session"`
	}
	if err := c.call(ctx, "session.new", map[string]string{
		"creationId": creation, "routeId": route, "cwd": cwd,
	}, &opened); err != nil {
		return err
	}
	s := opened.Session
	if s.Handle == "" || s.LogicalID == "" {
		return errors.New("missing session identity")
	}

	// The handle is for this daemon connection; use logicalId for recovery.
	var snapshot struct {
		Meta session `json:"meta"`
	}
	if err := c.call(ctx, "session.subscribe", map[string]any{
		"session": s.Handle, "maxBytes": 1 << 20,
	}, &snapshot); err != nil {
		return err
	}
	m := snapshot.Meta
	if m.Handle != s.Handle || m.LogicalID != s.LogicalID || m.SelectedRoute != route {
		return errors.New("session or route changed before submission")
	}

	id := rand.Text()
	fmt.Printf("Submit: MOGU_OPERATION_ID=%s (logical session %q)\n", id, s.LogicalID)
	var op receipt
	if err := c.call(ctx, "session.submit", map[string]any{
		"session": s.Handle, "operationId": id, "routeId": route,
		"expectedSelectionVersion": m.SelectionVersion, "intent": "next", "text": text,
	}, &op); err != nil {
		return err
	}
	return op.show(id, s.LogicalID)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "minimal-client:", terminal(err.Error()))
		os.Exit(1)
	}
}
