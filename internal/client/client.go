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
	"github.com/coder/websocket/wsjson"
	"github.com/yaocccc/mogu/internal/proto"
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
	ws      *websocket.Conn
	ctx     context.Context
	cancel  context.CancelCauseFunc
	events  chan Message
	writes  chan outbound
	mu      sync.Mutex
	next    uint64
	pending map[uint64]pending
}

func Dial(ctx context.Context, address, token string) (*Client, error) {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || (u.Scheme != "ws" && u.Scheme != "wss") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid daemon URL (use ws://host:port/ws or wss://host/ws; supply credentials separately)")
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = proto.WSPath
	}
	opts := &websocket.DialOptions{HTTPHeader: make(http.Header), HTTPClient: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	opts.HTTPHeader.Set("Authorization", "Bearer "+token)
	ws, resp, err := websocket.Dial(ctx, u.String(), opts)
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("daemon WebSocket upgrade: HTTP %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("connect daemon: %w", err)
	}
	ws.SetReadLimit(128 << 20)
	life, cancel := context.WithCancelCause(context.Background())
	c := &Client{ws: ws, ctx: life, cancel: cancel, events: make(chan Message, 256), writes: make(chan outbound, 32), pending: make(map[uint64]pending)}
	go c.writeLoop()
	go c.readLoop()
	return c, nil
}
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
			err := wsjson.Write(ctx, c.ws, w.frame)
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
		if err := wsjson.Read(c.ctx, c.ws, &f); err != nil {
			c.cancel(err)
			return
		}
		msg := Message{Frame: f}
		var waiter pending
		if f.Event == "" {
			c.mu.Lock()
			p, ok := c.pending[f.ID]
			delete(c.pending, f.ID)
			c.mu.Unlock()
			if !ok {
				continue
			}
			waiter = p
			msg.Tag = p.tag
			if p.tag == nil {
				p.reply <- f
				continue
			}
		}
		select {
		case c.events <- msg:
			if waiter.reply != nil {
				waiter.reply <- f
			}
		default:
			c.cancel(errors.New("client event queue full; reconnect to resynchronize"))
			return
		}
	}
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
	defer func() { c.mu.Lock(); delete(c.pending, id); c.mu.Unlock() }()
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-c.Done():
		return zero, c.Err()
	case c.writes <- outbound{ctx: ctx, frame: proto.Frame{ID: id, Method: method, Params: raw}}:
	}
	select {
	case r := <-p.reply:
		return r, nil
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-c.Done():
		// A peer may close immediately after a final complete response.
		select {
		case r := <-p.reply:
			return r, nil
		default:
			return zero, c.Err()
		}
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
