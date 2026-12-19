// Package client implements the mogud WebSocket protocol without a UI.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/secure"
)

// Message is either a pushed event or the response to an Ordered call. A
// single reader delivers both in wire order (not scheduler wake-up order).
type Message struct {
	proto.Frame
	Tag any
}
type pending struct {
	tag   any
	reply chan proto.Frame
}
type outbound struct {
	frame proto.Frame
	ctx   context.Context
}

type Client struct {
	ws      transport
	ctx     context.Context
	cancel  context.CancelCauseFunc
	events  chan Message
	writes  chan outbound
	mu      sync.Mutex
	next    uint64
	pending map[uint64]pending
	url     string
}

var errDaemonURL = errors.New("invalid daemon URL (use wss://host/ws, or ws:// to a loopback or private IPv4 address such as ws://127.0.0.1:8765/ws or ws://192.168.1.10:8765/ws; supply credentials separately)")

var (
	// ErrDaemonProtocol: the peer is not a compatible mogud (bad reply or
	// another protocol version).
	ErrDaemonProtocol = errors.New("daemon protocol mismatch")
	// ErrDaemonUnreachable: no WebSocket session could be established.
	ErrDaemonUnreachable = errors.New("daemon unreachable")
)

// ErrUnauthorized indicates a refused credential (Unix HTTP 401 or TCP close 4401).
// This is not authenticated evidence of revocation; retain saved credentials.
var ErrUnauthorized = errors.New("the daemon refused this device credential")

// upgradeError is a refused WebSocket upgrade. It never quotes the response.
type upgradeError struct {
	status int
	local  bool
}

func (e upgradeError) Error() string {
	return fmt.Sprintf("daemon WebSocket upgrade: HTTP %d", e.status)
}

func (e upgradeError) Is(target error) bool {
	if e.status != http.StatusUnauthorized {
		return false
	}
	// The private socket receives a token in the upgrade. On TCP the daemon
	// checks the RPC offer before the Noise handshake carries any proof.
	if e.local {
		return target == ErrUnauthorized
	}
	return target == ErrDaemonProtocol
}

// ErrNotPaired: the credential given for a TCP connection is not a paired
// device credential (for example an old master token). It is never sent;
// the client must be paired again with `mogud --pair`.
var ErrNotPaired = errors.New("this credential is not a paired device credential; pair this client again (run mogud --pair on the daemon host)")

// Dial connects to a daemon over TCP. Only a paired device credential is
// sent, and only to wss:// or to ws:// whose resolved peer is
// loopback or exactly the private IPv4 address and port of the URL; no
// proxy, cookie jar or redirect is used. Both checks happen before any
// network activity.
func Dial(ctx context.Context, address, token string) (*Client, error) {
	u, peer, err := checkedAddress(address)
	if err != nil {
		return nil, errDaemonURL
	}
	if !ValidDeviceCredential(token) {
		return nil, ErrNotPaired
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = proto.WSPath
	}
	setup, cancel := context.WithTimeout(ctx, pairSetupTimeout)
	defer cancel()
	ws, err := upgrade(setup, u.String(), remoteOptions(peer, proto.RPCSubprotocol))
	if err != nil {
		return nil, err
	}
	conn, err := secure.Client(setup, ws, token, readLimit)
	if err != nil {
		_ = ws.CloseNow()
		if errors.Is(err, secure.ErrUnauthorized) {
			return nil, ErrUnauthorized
		}
		return nil, err
	}
	return newClient(conn, u.String()), nil
}

// The Unix socket dial retains the public WebSocket URL for display only.
func websocketAddress(address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || (u.Scheme != "ws" && u.Scheme != "wss") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errDaemonURL
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = proto.WSPath
	}
	return u.String(), nil
}

const readLimit = 128 << 20

// Only the Unix socket uses a raw WebSocket as the application transport.
type transport interface {
	Read(context.Context) (websocket.MessageType, []byte, error)
	Write(context.Context, websocket.MessageType, []byte) error
	CloseNow() error
}

func remoteOptions(peer peerRule, extra ...string) *websocket.DialOptions {
	return &websocket.DialOptions{HTTPClient: pairHTTPClient(peer), Subprotocols: append([]string{proto.WSSubprotocol}, extra...)}
}

func upgrade(ctx context.Context, address string, opts *websocket.DialOptions) (*websocket.Conn, error) {
	ws, resp, err := websocket.Dial(ctx, address, opts)
	if err != nil {
		if resp != nil {
			return nil, upgradeError{status: resp.StatusCode, local: opts.HTTPHeader.Get("Authorization") != ""}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrDaemonUnreachable
	}
	// TCP selects Noise, Unix selects RPC. Never start a session without it.
	selected := resp.Header.Values("Sec-WebSocket-Protocol")
	if len(selected) != 1 || selected[0] != opts.Subprotocols[0] {
		_ = ws.CloseNow()
		return nil, ErrDaemonProtocol
	}
	return ws, nil
}

func newClient(ws transport, address string) *Client {
	life, cancel := context.WithCancelCause(context.Background())
	c := &Client{ws: ws, ctx: life, cancel: cancel, events: make(chan Message, 256), writes: make(chan outbound, 32), pending: make(map[uint64]pending), url: address}
	go c.writeLoop()
	go c.readLoop()
	return c
}

// URL is the validated endpoint this client dialed. It never contains
// credentials: Dial rejects user info, query and fragment.
func (c *Client) URL() string { return c.url }

func (c *Client) Events() <-chan Message { return c.events }
func (c *Client) Done() <-chan struct{}  { return c.ctx.Done() }
func (c *Client) Err() error             { return context.Cause(c.ctx) }
func (c *Client) Close()                 { c.cancel(errors.New("daemon connection closed")); _ = c.ws.CloseNow() }
func (c *Client) writeLoop() {
	for {
		select {
		case <-c.Done():
			return
		case w := <-c.writes:
			if w.ctx.Err() != nil {
				continue
			}
			ctx, cancel := context.WithTimeout(c.ctx, 15*time.Second)
			data, err := json.Marshal(w.frame)
			if err == nil {
				err = c.ws.Write(ctx, websocket.MessageText, data)
			}
			cancel()
			if err != nil {
				c.cancel(err)
				_ = c.ws.CloseNow()
				return
			}
		}
	}
}
func (c *Client) readLoop() {
	defer close(c.events)
	defer c.ws.CloseNow()
	for {
		var f proto.Frame
		_, data, err := c.ws.Read(c.ctx)
		if err == nil && json.Unmarshal(data, &f) != nil {
			err = ErrDaemonProtocol
		}
		if err != nil {
			c.cancel(err)
			return
		}
		if !c.deliver(f) {
			c.cancel(errors.New("client event queue full; reconnect to resynchronize"))
			return
		}
	}
}

// Publish an ordered response and notify its waiter under the same lock
// used by cancellation. Neither send can block: each reply has one slot.
func (c *Client) deliver(f proto.Frame) bool {
	var p pending
	if f.Event == "" {
		c.mu.Lock()
		defer c.mu.Unlock()
		var ok bool
		p, ok = c.pending[f.ID]
		if !ok {
			return true
		}
		delete(c.pending, f.ID)
	}
	if f.Event != "" || p.tag != nil {
		select {
		case c.events <- Message{Frame: f, Tag: p.tag}:
		default:
			return false
		}
	}
	if p.reply != nil {
		p.reply <- f
	}
	return true
}

func (c *Client) request(ctx context.Context, method string, params, tag any) (proto.Frame, error) {
	var zero proto.Frame
	if err := c.Err(); err != nil {
		return zero, err
	}
	if params == nil {
		params = struct{}{}
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return zero, err
	}
	p := pending{tag: tag, reply: make(chan proto.Frame, 1)}
	c.mu.Lock()
	c.next++
	id := c.next
	c.pending[id] = p
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		err = ctx.Err()
	case <-c.Done():
		err = c.Err()
	case c.writes <- outbound{ctx: ctx, frame: proto.Frame{ID: id, Method: method, Params: raw}}:
		select {
		case r := <-p.reply:
			return r, nil
		case <-ctx.Done():
			err = ctx.Err()
		case <-c.Done():
			err = c.Err()
		}
	}
	// Cancellation wins only if the reader has not claimed this ID. Once
	// removed, no late response can appear in Events.
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
	select {
	case r := <-p.reply:
		return r, nil
	default:
		return zero, err
	}
}

// Call correlates a single response. Cancellation stops waiting, not the
// daemon operation. Never retry an interrupted write-like call automatically.
func (c *Client) Call(ctx context.Context, method string, params, result any) error {
	r, err := c.request(ctx, method, params, nil)
	if err != nil {
		return err
	}
	if r.Error != nil {
		return r.Error
	}
	if result != nil {
		return json.Unmarshal(r.Result, result)
	}
	return nil
}

// Ordered routes the response (including daemon errors) through Events, in
// order with patches. It returns a local error if delivery was interrupted.
func (c *Client) Ordered(ctx context.Context, method string, params, tag any) error {
	_, err := c.OrderedFailed(ctx, method, params, tag)
	return err
}

// OrderedFailed is Ordered that also reports whether the daemon answered
// with an error, so a caller sending a sequence can stop. The response
// itself is still delivered through Events.
func (c *Client) OrderedFailed(ctx context.Context, method string, params, tag any) (bool, error) {
	if tag == nil {
		return false, errors.New("ordered request requires tag")
	}
	r, err := c.request(ctx, method, params, tag)
	return err == nil && r.Error != nil, err
}
