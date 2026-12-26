package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend/stdiorpc"
)

// Event is a server notification, or a request requiring a method-specific
// response. Transport never approves, selects an option, or synthesizes a result.
type Event struct {
	Method  string
	Params  json.RawMessage
	Request *Request
	merged  uint64
}

// FrameCount preserves the raw ingress fence even when a queued delta
// represents multiple notifications. It is not part of the wire format.
func (e Event) FrameCount() uint64 { return 1 + e.merged }

type Request struct {
	c        *Client
	id       json.RawMessage
	key      string
	received time.Time
}

func (r *Request) ReceivedAt() time.Time { return r.received }
func (r *Request) MatchesID(raw json.RawMessage) bool {
	k, ok := stdiorpc.IDKey(raw)
	return ok && k == r.key
}
func (r *Request) Pending() bool {
	r.c.mu.Lock()
	defer r.c.mu.Unlock()
	return r.c.conn.Err() == nil && r.c.requests[r.key] == r
}

func (r *Request) ID() json.RawMessage { return bytes.Clone(r.id) }

// Reply and Reject are single use and scoped to the issuing connection. Reject
// sends a JSON-RPC error, never an approval. For known methods the adapter should
// prefer the native denial response. ServerRequest/resolved invalidates the token.
func (r *Request) Reply(ctx context.Context, result any) error {
	return r.ReplyChecked(ctx, result, nil)
}

// ReplyChecked validates adapter ownership and expiry under the write gate,
// then competes with native withdrawal to consume the exact request token.
func (r *Request) ReplyChecked(ctx context.Context, result any, check func() error) error {
	return r.reply(ctx, map[string]any{"id": r.id, "result": result}, check, nil)
}

var ErrEventsPending = errors.New("codex event fence advanced")

// ReplyAtFence refuses a grant if ingress advanced since the adapter validated
// its scope. The request is not consumed on ErrEventsPending.
func (r *Request) ReplyAtFence(ctx context.Context, result any, check func() error, processed uint64) error {
	return r.reply(ctx, map[string]any{"id": r.id, "result": result}, check, &processed)
}
func (r *Request) Reject(ctx context.Context, code int) error {
	return r.reply(ctx, map[string]any{"id": r.id, "error": map[string]any{"code": code, "message": "request declined"}}, nil, nil)
}
func (r *Request) reply(ctx context.Context, msg any, check func() error, fence *uint64) error {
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
		if fence != nil && r.c.received != *fence {
			return ErrEventsPending
		}
		delete(r.c.requests, r.key)
		return nil
	})
	return err
}

// Reject duplicate top-level keys: encoding/json's last-key-wins behavior is
// inappropriate for a correlation or approval envelope.
func object(raw []byte) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return nil, ErrProtocol
	}
	m := map[string]json.RawMessage{}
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

func (c *Client) dropEvents() {
	select {
	case <-c.conn.Done():
		return
	default:
	}
	if c.drop != nil {
		c.dropOnce.Do(func() { close(c.drop) })
	}
	if c.pumpDone != nil {
		<-c.pumpDone
	}
}

func (c *Client) read() {
	s := stdiorpc.FrameScanner(c.conn.Out(), maxFrame, false, ErrProtocol)
	for s.Scan() {
		if err := c.frame(s.Bytes()); err != nil {
			if err != ErrClosed {
				c.dropEvents()
			}
			c.conn.Stop(err)
			return
		}
	}
	if s.Err() != nil {
		c.dropEvents()
		c.conn.Stop(ErrProtocol)
	} else {
		c.conn.Stop(ErrClosed)
	}
}
func (c *Client) frame(line []byte) error {
	m, err := object(line)
	if err != nil {
		return err
	}
	id := m["id"]
	if meth := m["method"]; meth != nil {
		var name string
		if json.Unmarshal(meth, &name) != nil || name == "" || len(name) > 256 || m["result"] != nil || m["error"] != nil {
			return ErrProtocol
		}
		ev := Event{Method: name, Params: m["params"]}
		if id != nil {
			key, ok := stdiorpc.IDKey(id)
			if !ok {
				return ErrProtocol
			}
			r := &Request{c: c, id: id, key: key, received: time.Now()}
			c.mu.Lock()
			_, dup := c.seen[key]
			if dup || len(c.requests) >= maxPending || len(c.seen) >= 65536 {
				c.mu.Unlock()
				return ErrProtocol
			}
			c.seen[key] = struct{}{}
			c.requests[key] = r
			c.mu.Unlock()
			ev.Request = r
		} else if name == "serverRequest/resolved" {
			var p struct{ RequestID json.RawMessage }
			if json.Unmarshal(ev.Params, &p) != nil {
				return ErrProtocol
			}
			k, ok := stdiorpc.IDKey(p.RequestID)
			if !ok {
				return ErrProtocol
			}
			c.mu.Lock()
			delete(c.requests, k)
			c.mu.Unlock()
		}
		c.mu.Lock()
		c.received++
		c.mu.Unlock()
		select {
		case c.incoming <- ev:
			return nil
		case <-c.conn.Done():
			return ErrClosed
		}
	}
	n, e := strconv.ParseInt(string(id), 10, 64)
	if e != nil || n < 1 || m["params"] != nil || (m["result"] == nil) == (m["error"] == nil) {
		return ErrProtocol
	}
	res := response{result: m["result"]}
	var invalidRequest string
	if raw := m["error"]; raw != nil {
		v, err := object(raw)
		if err != nil || v["message"] == nil || v["message"][0] != '"' {
			return ErrProtocol
		}
		code, e := strconv.ParseInt(string(v["code"]), 10, 64)
		if e != nil {
			return ErrProtocol
		}
		// Keep native IDs, paths and other free-form error text out of errors.
		// Codex uses the same invalid-params code for several different refusals.
		msg := v["message"]
		if code == -32600 && json.Unmarshal(msg, &invalidRequest) != nil {
			return ErrProtocol
		}
		referenced := code == -32602 && bytes.HasPrefix(msg, []byte(`"cannot delete thread `)) &&
			(bytes.HasSuffix(msg, []byte(`: forked history still references it"`)) ||
				bytes.HasSuffix(msg, []byte(` exists; delete the attached thread first"`)))
		res.err = &RemoteError{Code: code, ThreadReferenced: referenced}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if n > c.next {
		return ErrProtocol
	}
	if call := c.pending[n]; call != nil {
		if !call.writing {
			return ErrProtocol
		}
		if res.err != nil && call.threadReadID != "" {
			res.err.ThreadNotLoaded = invalidRequest == "thread not loaded: "+call.threadReadID
		}
		res.received = c.received
		if c.testBeforeReply != nil {
			c.testBeforeReply()
		}
		call.reply <- res
		delete(c.pending, n)
	}
	return nil // A timed-out ID is never reissued.
}

// Only join adjacent, unambiguous display notifications. Leave all other
// payloads (including duplicate keys and unknown fields) to normal validation.
// Bound both re-encoding work and the number of frames one slot can absorb.
func mergeDelta(last *Event, next Event) bool {
	const batchBytes = 16 << 10
	if last.Request != nil || next.Request != nil || last.Method != next.Method || last.FrameCount() >= 32 || len(last.Params)+len(next.Params) > batchBytes {
		return false
	}
	switch next.Method {
	case "item/agentMessage/delta", "item/commandExecution/outputDelta", "item/fileChange/outputDelta":
	default:
		return false
	}
	parse := func(raw json.RawMessage) map[string]json.RawMessage {
		m, err := object(raw)
		if err != nil || len(m) != 4 || !utf8.Valid(raw) {
			return nil
		}
		for _, key := range []string{"threadId", "turnId", "itemId", "delta"} {
			if v := m[key]; len(v) == 0 || v[0] != '"' {
				return nil
			}
		}
		return m
	}
	a, b := parse(last.Params), parse(next.Params)
	if a == nil || b == nil || !bytes.Equal(a["threadId"], b["threadId"]) || !bytes.Equal(a["turnId"], b["turnId"]) || !bytes.Equal(a["itemId"], b["itemId"]) {
		return false
	}
	var x, y string
	if json.Unmarshal(a["delta"], &x) != nil || json.Unmarshal(b["delta"], &y) != nil {
		return false
	}
	a["delta"], _ = json.Marshal(x + y)
	raw, err := json.Marshal(a)
	if err != nil || len(raw) > batchBytes {
		return false
	}
	last.Params = raw
	last.merged++
	return true
}

// Keep the response reader independent of an actor waiting for a call. Bound
// both retained count and bytes; overflow fails the stream rather than dropping
// approval/terminal notifications and later claiming a false idle state.
func (c *Client) pump() {
	defer func() {
		close(c.events)
		if c.pumpDone != nil {
			close(c.pumpDone)
		}
	}()
	var q stdiorpc.Queue[Event]
	input, stop := c.incoming, c.conn.Done()
	for input != nil || q.Len() > 0 {
		select {
		case <-c.drop:
			return
		case <-stop:
			// The adapter may still be waiting for the last RPC. A natural
			// disconnect leaves validated events available until explicit Close.
			if input == nil || c.conn.Err() != ErrClosed {
				return
			}
			input, stop = nil, c.conn.Discard()
			continue
		default:
		}
		var out chan Event
		var first Event
		if q.Len() > 0 {
			out = c.events
			first = q.Peek()
		}
		select {
		case <-c.drop:
			return
		case <-stop:
			// The adapter may still be waiting for the last RPC. A natural
			// disconnect leaves validated events available until explicit Close.
			if input == nil || c.conn.Err() != ErrClosed {
				return
			}
			input, stop = nil, c.conn.Discard()
		case ev := <-input:
			if last, ok := q.PeekLast(); ok {
				oldSize := len(last.Params)
				if mergeDelta(&last, ev) {
					if q.Bytes()-oldSize+len(last.Params) > maxEventBytes {
						c.conn.Stop(ErrLimit)
						return
					}
					q.ReplaceLast(last, oldSize, len(last.Params))
					continue
				}
			}
			if q.Len() >= maxEvents || q.Bytes()+len(ev.Params) > maxEventBytes {
				c.conn.Stop(ErrLimit)
				return
			}
			q.Push(ev, len(ev.Params))
		case out <- first:
			q.Pop(len(first.Params), 128)
		}
	}
}
