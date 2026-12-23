package agy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"time"
	"unicode/utf8"
)

// Event is an inbound ACP server notification or reverse request.
// The transport layer never auto-approves permissions or fabricates replies.
type Event struct {
	Seq     uint64
	Method  string
	Params  json.RawMessage
	Request *Request
}

// Request represents a single inbound reverse request from `agy acp`.
// Its ID space is completely separate from outbound Client.Call IDs.
type Request struct {
	c        *Client
	id       json.RawMessage
	key      string
	received time.Time
}

func (r *Request) ID() json.RawMessage   { return bytes.Clone(r.id) }
func (r *Request) ReceivedAt() time.Time { return r.received }

func (r *Request) MatchesID(raw json.RawMessage) bool {
	k, ok := idKey(raw)
	return ok && k == r.key
}

func (r *Request) Pending() bool {
	r.c.mu.Lock()
	defer r.c.mu.Unlock()
	return r.c.err == nil && r.c.requests[r.key] == r
}

// Reply sends a correlated JSON-RPC 2.0 result at most once.
func (r *Request) Reply(ctx context.Context, result any) error {
	return r.ReplyChecked(ctx, result, nil)
}

// ReplyChecked validates caller ownership/expiry under the write gate and
// competes atomically with `$/cancel_request` withdrawal and competing answers.
func (r *Request) ReplyChecked(ctx context.Context, result any, check func() error) error {
	return r.reply(ctx, map[string]any{"jsonrpc": "2.0", "id": r.id, "result": result}, check)
}

// Reject sends a correlated JSON-RPC 2.0 error response without raw details.
func (r *Request) Reject(ctx context.Context, code int) error {
	msg := "request declined"
	switch code {
	case -32601:
		msg = "method not found"
	case -32602:
		msg = "invalid params"
	case -32800:
		msg = "request cancelled"
	}
	return r.reply(ctx, map[string]any{
		"jsonrpc": "2.0",
		"id":      r.id,
		"error":   map[string]any{"code": code, "message": msg},
	}, nil)
}

// CancelPermission answers a `session/request_permission` request with the
// ACP v1 `cancelled` outcome, never granting an approval.
func (r *Request) CancelPermission(ctx context.Context) error {
	return r.Reply(ctx, map[string]any{
		"outcome": map[string]string{"outcome": "cancelled"},
	})
}

func (r *Request) reply(ctx context.Context, msg any, check func() error) error {
	_, err := r.c.writeChecked(ctx, msg, func() error {
		if check != nil {
			if err := check(); err != nil {
				return err
			}
		}
		r.c.mu.Lock()
		defer r.c.mu.Unlock()
		if r.c.requests[r.key] != r {
			return ErrStale
		}
		delete(r.c.requests, r.key)
		return nil
	})
	return err
}

func idKey(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || len(raw) > 514 || string(raw) == "null" {
		return "", false
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil || s == "" {
			return "", false
		}
		return "s:" + s, true
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil {
		return "", false
	}
	return "i:" + strconv.FormatInt(n, 10), true
}

// object decodes a single JSON object while rejecting invalid UTF-8, duplicate
// top-level keys, excessive key counts, and trailing tokens.
func object(raw []byte) (map[string]json.RawMessage, error) {
	if !utf8.Valid(raw) {
		return nil, ErrProtocol
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return nil, ErrProtocol
	}
	m := make(map[string]json.RawMessage, 8)
	for d.More() {
		t, e := d.Token()
		k, ok := t.(string)
		if e != nil || !ok || m[k] != nil || len(m) >= 32 {
			return nil, ErrProtocol
		}
		var v json.RawMessage
		if d.Decode(&v) != nil {
			return nil, ErrProtocol
		}
		m[k] = v
	}
	if _, err = d.Token(); err != nil {
		return nil, ErrProtocol
	}
	if _, err = d.Token(); !errors.Is(err, io.EOF) {
		return nil, ErrProtocol
	}
	return m, nil
}

func validJSONRPC2(m map[string]json.RawMessage) bool {
	raw := m["jsonrpc"]
	if len(raw) == 0 || raw[0] != '"' {
		return false
	}
	var v string
	return json.Unmarshal(raw, &v) == nil && v == "2.0"
}

func frameScanner(r io.Reader) *bufio.Scanner {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 4096), maxFrame)
	scanned := 0
	s.Split(func(data []byte, eof bool) (int, []byte, error) {
		if i := bytes.IndexByte(data[scanned:], '\n'); i >= 0 {
			i += scanned
			scanned = 0
			line := data[:i]
			if len(line) > 0 && line[len(line)-1] == '\r' {
				line = line[:len(line)-1]
			}
			return i + 1, line, nil
		}
		if eof && len(data) > 0 {
			return 0, nil, ErrProtocol
		}
		scanned = len(data)
		return 0, nil, nil
	})
	return s
}

func (c *Client) read() {
	s := frameScanner(c.out)
	for s.Scan() {
		if err := c.frame(s.Bytes()); err != nil {
			c.stop(err)
			return
		}
	}
	if s.Err() != nil {
		c.stop(ErrProtocol)
	} else {
		c.stop(ErrClosed)
	}
}

func (c *Client) frame(line []byte) error {
	if len(line) == 0 {
		return ErrProtocol
	}
	m, err := object(line)
	if err != nil || !validJSONRPC2(m) {
		return ErrProtocol
	}
	id, hasID := m["id"]
	if meth, hasMethod := m["method"]; hasMethod {
		var name string
		if json.Unmarshal(meth, &name) != nil || name == "" || len(name) > 256 || m["result"] != nil || m["error"] != nil {
			return ErrProtocol
		}
		ev := Event{Method: name, Params: bytes.Clone(m["params"])}
		if hasID {
			key, ok := idKey(id)
			if !ok {
				return ErrProtocol
			}
			r := &Request{c: c, id: bytes.Clone(id), key: key, received: time.Now()}
			c.mu.Lock()
			_, dup := c.seen[key]
			if dup || len(c.requests) >= maxPending || len(c.seen) >= 65536 {
				c.mu.Unlock()
				return ErrProtocol
			}
			c.seen[key] = struct{}{}
			c.requests[key] = r
			c.frameSeq++
			c.received++
			ev.Seq = c.frameSeq
			c.mu.Unlock()
			ev.Request = r
		} else {
			if name == "$/cancel_request" {
				var p struct {
					RequestID json.RawMessage `json:"requestId"`
				}
				if len(ev.Params) == 0 || json.Unmarshal(ev.Params, &p) != nil {
					return ErrProtocol
				}
				k, ok := idKey(p.RequestID)
				if !ok {
					return ErrProtocol
				}
				c.mu.Lock()
				delete(c.requests, k)
				c.mu.Unlock()
			}
			c.mu.Lock()
			c.frameSeq++
			c.received++
			ev.Seq = c.frameSeq
			c.mu.Unlock()
		}
		select {
		case c.incoming <- ev:
			return nil
		case <-c.done:
			return ErrClosed
		}
	}

	if !hasID {
		return ErrProtocol
	}
	n, e := strconv.ParseInt(string(id), 10, 64)
	_, hasResult := m["result"]
	_, hasError := m["error"]
	if e != nil || n < 1 || m["params"] != nil || hasResult == hasError {
		return ErrProtocol
	}
	res := response{result: bytes.Clone(m["result"])}
	if hasError {
		errObj, err := object(m["error"])
		if err != nil || len(errObj["message"]) == 0 || errObj["message"][0] != '"' {
			return ErrProtocol
		}
		var msgText string
		if json.Unmarshal(errObj["message"], &msgText) != nil {
			return ErrProtocol
		}
		code, err := strconv.ParseInt(string(errObj["code"]), 10, 64)
		if err != nil {
			return ErrProtocol
		}
		res.err = classifyRemoteError(code)
	}

	c.mu.Lock()
	if n > c.next {
		c.mu.Unlock()
		return ErrProtocol
	}
	if _, already := c.answered[n]; already {
		c.mu.Unlock()
		return ErrProtocol
	}
	if call := c.pending[n]; call != nil {
		if !call.writing {
			c.mu.Unlock()
			return ErrProtocol
		}
		c.answered[n] = struct{}{}
		c.frameSeq++
		res.received = c.received
		res.seq = c.frameSeq
		call.reply <- res
		delete(c.pending, n)
		c.mu.Unlock()
		return nil
	}
	c.frameSeq++
	res.received = c.received
	res.seq = c.frameSeq
	if len(c.answered) < 65536 {
		c.answered[n] = struct{}{}
	}
	hook := c.late[n]
	if hook != nil {
		delete(c.late, n)
	}
	c.mu.Unlock()
	if hook != nil {
		var rErr error
		if res.err != nil {
			rErr = res.err
		}
		hook(res.result, CallMeta{EventsBefore: res.received, FrameSeq: res.seq}, rErr)
	}
	return nil
}

// pump decouples stdout response reading from event consumers while bounding
// both queued event count and retained payload bytes. Overflow fails closed.
func (c *Client) pump() {
	defer close(c.events)
	var q []Event
	head := 0
	size := 0
	input, stop := c.incoming, c.done
	for input != nil || head < len(q) {
		var out chan Event
		var first Event
		if head < len(q) {
			out = c.events
			first = q[head]
		}
		select {
		case <-stop:
			if input == nil || c.Err() != ErrClosed {
				return
			}
			input, stop = nil, c.discard
		case ev := <-input:
			size += len(ev.Params)
			if len(q)-head >= maxEvents || size > maxEventBytes {
				c.stop(ErrLimit)
				return
			}
			q = append(q, ev)
		case out <- first:
			size -= len(first.Params)
			q[head] = Event{}
			head++
			if head == len(q) {
				if cap(q) > 128 {
					q = nil
				} else {
					q = q[:0]
				}
				head = 0
			} else if head >= cap(q)/2 {
				n := copy(q, q[head:])
				clear(q[n:])
				q, head = q[:n], 0
			}
		}
	}
}
