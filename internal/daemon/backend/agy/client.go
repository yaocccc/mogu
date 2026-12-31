package agy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend/procutil"
	"github.com/yaocccc/mogu/internal/daemon/backend/stdiorpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const (
	maxFrame      = stdiorpc.DefaultMaxFrame
	maxPending    = 64
	maxQueue      = 256
	maxEventBytes = 32 << 20
	writeTimeout  = 15 * time.Second
	drainTimeout  = time.Second
)

var (
	errClientClosed = errors.New("agy acp client closed")
	errProtocol     = errors.New("agy acp protocol violation")
	errLimit        = errors.New("agy acp limit exceeded")
	errAuthRequired = errors.New("agy authentication required")
)

type writeStatus = stdiorpc.WriteStatus

const (
	writeNone     = stdiorpc.WriteNone
	writePartial  = stdiorpc.WritePartial
	writeComplete = stdiorpc.WriteComplete
)

type remoteError struct {
	Code int64
}

func (e *remoteError) Error() string { return fmt.Sprintf("agy acp error %d", e.Code) }

type rpcCallMsg struct {
	JSONRPC string `json:"jsonrpc"`
	ID      uint64 `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type rpcNotifyMsg struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type rpcReplyMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result"`
}

type rpcErrObj struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcErrorMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   rpcErrObj       `json:"error"`
}

type sessionUpdate struct {
	SessionID string
	Kind      string
	Text      string // pre-decoded text for agent_message_chunk / agent_thought_chunk
}

type rpcEvent struct {
	Seq      uint64
	FrameSeq uint64
	Method   string
	Params   json.RawMessage
	Update   sessionUpdate
	Request  *rpcRequest

	promptReply uint64 // ordered handoff between overlapping session/prompt calls
}

type rpcRequest struct {
	c   *client
	id  json.RawMessage
	key string
}

func (r *rpcRequest) ReplyChecked(ctx context.Context, result any, onWrite func() error) (writeStatus, error) {
	return r.replyChecked(ctx, rpcReplyMsg{JSONRPC: "2.0", ID: r.id, Result: result}, onWrite)
}

func (r *rpcRequest) CancelPermission(ctx context.Context) error {
	return r.finishAutomatic(r.CancelPermissionChecked(ctx, nil))
}

func (r *rpcRequest) CancelPermissionChecked(ctx context.Context, onWrite func() error) (writeStatus, error) {
	type outcome struct {
		Outcome string `json:"outcome"`
	}
	type body struct {
		Outcome outcome `json:"outcome"`
	}
	return r.ReplyChecked(ctx, body{Outcome: outcome{Outcome: "cancelled"}}, onWrite)
}

func (r *rpcRequest) CancelElicitation(ctx context.Context) error {
	return r.finishAutomatic(r.CancelElicitationChecked(ctx, nil))
}

func (r *rpcRequest) CancelElicitationChecked(ctx context.Context, onWrite func() error) (writeStatus, error) {
	type body struct {
		Action string `json:"action"`
	}
	return r.ReplyChecked(ctx, body{Action: "cancel"}, onWrite)
}

func (r *rpcRequest) Reject(ctx context.Context, code int) error {
	msg := "request declined"
	switch code {
	case -32601:
		msg = "method not found"
	case -32602:
		msg = "invalid params"
	}
	return r.finishAutomatic(r.replyChecked(ctx, rpcErrorMsg{
		JSONRPC: "2.0",
		ID:      r.id,
		Error:   rpcErrObj{Code: code, Message: msg},
	}, nil))
}

// Automatic replies have no dialog left to retry. Fail the connection rather
// than orphan a request if the write gate never admitted its reply. Explicit
// answers use the checked methods directly and remain retryable before write.
func (r *rpcRequest) finishAutomatic(st writeStatus, err error) error {
	if err != nil && st == writeNone {
		c := r.c
		c.mu.Lock()
		pending := c.requests[r.key] == r
		c.mu.Unlock() // Stop's cleanup takes c.mu.
		// On leader exit stdin is already closed while the transport
		// drains stdout. Its bounded shutdown will retire the request.
		if pending && c.Err() == nil {
			c.stop(fmt.Errorf("agy acp automatic reply failed: %w", err))
		}
	}
	return err
}

func (r *rpcRequest) replyChecked(ctx context.Context, msg any, onWrite func() error) (writeStatus, error) {
	return r.c.writeChecked(ctx, msg, func() error {
		r.c.mu.Lock()
		if r.c.requests[r.key] != r {
			r.c.mu.Unlock()
			return driver.ErrNotFound
		}
		r.c.mu.Unlock()
		if onWrite != nil {
			if err := onWrite(); err != nil {
				return err
			}
		}
		r.c.mu.Lock()
		if r.c.requests[r.key] != r {
			r.c.mu.Unlock()
			return driver.ErrNotFound
		}
		delete(r.c.requests, r.key)
		r.c.mu.Unlock()
		return nil
	})
}

type rpcResponse struct {
	result   json.RawMessage
	err      error
	afterSeq uint64
}

type clientConfig struct {
	Bin          string
	Dir          string
	ExtraArgs    []string
	GeminiDir    string
	AppDataDir   string
	Env          []string
	CloseTimeout time.Duration
}

type agentCaps struct {
	image  bool
	resume bool
	close  bool
}

type client struct {
	conn   *stdiorpc.Conn
	events chan rpcEvent

	mu            sync.Mutex
	next          uint64
	frameSeq      uint64
	recvSeq       uint64
	configRecvSeq uint64
	pending       map[uint64]chan rpcResponse
	overlap       [2]uint64
	requests      map[string]*rpcRequest
	queue         stdiorpc.Queue[rpcEvent]
	wake          chan struct{}
	stopped       bool

	caps        agentCaps
	authMethods []string

	wg sync.WaitGroup
}

func (c *client) connOpts() stdiorpc.Options {
	return stdiorpc.Options{
		MaxFrame:          maxFrame,
		WriteTimeout:      writeTimeout,
		DrainTimeout:      drainTimeout,
		ErrClosed:         errClientClosed,
		ErrProtocol:       errProtocol,
		ErrLimit:          errLimit,
		ErrUnknown:        driver.ErrDeliveryUnknown,
		ErrCleanup:        procutil.ErrCleanup,
		WrapWriteErr:      true,
		PreferSpecificErr: true,
		OnStop: func(finalErr error) {
			c.mu.Lock()
			c.stopped = true
			for id, ch := range c.pending {
				ch <- rpcResponse{err: finalErr, afterSeq: c.recvSeq}
				delete(c.pending, id)
			}
			clear(c.requests)
			c.signalWakeLocked()
			c.mu.Unlock()
		},
	}
}

func startClient(ctx context.Context, cfg clientConfig) (*client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	args := []string{"acp"}
	if !slices.Contains(cfg.ExtraArgs, "--disable-telemetry") {
		args = append(args, "--disable-telemetry")
	}
	if cfg.GeminiDir != "" {
		args = append(args, "--gemini-dir", cfg.GeminiDir)
	}
	if cfg.AppDataDir != "" {
		args = append(args, "--app-data-dir", cfg.AppDataDir)
	}
	args = append(args, cfg.ExtraArgs...)

	cmd := exec.Command(cfg.Bin, args...)
	cmd.Dir = cfg.Dir
	if len(cfg.Env) > 0 {
		cmd.Env = cfg.Env
	}

	c := &client{
		events:   make(chan rpcEvent, 32),
		pending:  map[uint64]chan rpcResponse{},
		requests: map[string]*rpcRequest{},
		wake:     make(chan struct{}, 1),
	}
	opts := c.connOpts()
	opts.CloseTimeout = cfg.CloseTimeout
	conn, err := stdiorpc.Start(cmd, opts)
	if err != nil {
		return nil, err
	}
	c.conn = conn

	c.wg.Go(c.readLoop)
	c.wg.Go(c.pumpLoop)
	return c, nil
}

// Negotiate ACP v1 with strict client capabilities (no host fs/terminal callbacks).
// The binding already owns the transport, including on negotiation failure.
func (c *client) initialize(ctx context.Context) error {
	var initRes struct {
		ProtocolVersion   int             `json:"protocolVersion"`
		AgentCapabilities json.RawMessage `json:"agentCapabilities"`
		AuthMethods       []struct {
			ID string `json:"id"`
		} `json:"authMethods"`
	}
	_, err := c.Call(ctx, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"terminal": false,
			"fs":       map[string]bool{"readTextFile": false, "writeTextFile": false},
			"elicitation": map[string]any{
				"form": map[string]any{},
			},
		},
		"clientInfo": map[string]string{"name": "mogu", "version": "1"},
	}, &initRes)
	if err != nil {
		return err
	}
	if initRes.ProtocolVersion != 1 {
		return fmt.Errorf("%w: unsupported ACP protocolVersion %d", errProtocol, initRes.ProtocolVersion)
	}
	c.caps = parseAgentCaps(initRes.AgentCapabilities)
	for _, m := range initRes.AuthMethods {
		if m.ID != "" {
			c.authMethods = append(c.authMethods, m.ID)
		}
	}
	return nil
}

func parseAgentCaps(raw json.RawMessage) agentCaps {
	var body struct {
		PromptCaps  map[string]json.RawMessage `json:"promptCapabilities"`
		SessionCaps map[string]json.RawMessage `json:"sessionCapabilities"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return agentCaps{}
	}
	supports := func(m map[string]json.RawMessage, k string) bool {
		v, ok := m[k]
		if !ok || len(v) == 0 {
			return false
		}
		trimmed := bytes.TrimSpace(v)
		return bytes.Equal(trimmed, []byte("true")) || (len(trimmed) > 0 && trimmed[0] == '{')
	}
	return agentCaps{
		image:  supports(body.PromptCaps, "image"),
		resume: supports(body.SessionCaps, "resume"),
		close:  supports(body.SessionCaps, "close"),
	}
}

func (c *client) hasAuthMethod(id string) bool { return slices.Contains(c.authMethods, id) }
func (c *client) Events() <-chan rpcEvent      { return c.events }
func (c *client) Done() <-chan struct{}        { return c.conn.Done() }
func (c *client) Err() error                   { return c.conn.Err() }

func (c *client) configSeq() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.configRecvSeq
}

func (c *client) frameSeqNow() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.frameSeq
}

func (c *client) isPending(id uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn.Err() != nil {
		return false
	}
	_, ok := c.pending[id]
	return ok
}

// For a successfully written call, only the reader or OnStop can remove
// pending, and both publish to its one-slot channel under the same lock.
// Done may already be closed before OnStop acquires that lock.
func (c *client) replyClaimed(id uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pending[id] == nil
}

func (c *client) stop(err error) { c.conn.Stop(err) }

func (c *client) signalWakeLocked() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *client) Close() error {
	err := c.conn.Close()
	c.wg.Wait()
	return err
}

func (c *client) Notify(ctx context.Context, method string, params any) (writeStatus, error) {
	return c.notifyChecked(ctx, method, params, nil)
}

func (c *client) notifyChecked(ctx context.Context, method string, params any, check func() error) (writeStatus, error) {
	if params == nil {
		params = struct{}{}
	}
	return c.writeChecked(ctx, rpcNotifyMsg{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	}, check)
}

// startCall runs check under the write gate with the allocated RPC id and
// returns without waiting for the reply.
func (c *client) startCall(ctx context.Context, method string, params any, check func(uint64) error) (writeStatus, uint64, <-chan rpcResponse, error) {
	c.mu.Lock()
	if err := c.conn.Err(); err != nil {
		c.mu.Unlock()
		return writeNone, 0, nil, err
	}
	if len(c.pending) >= maxPending {
		c.mu.Unlock()
		return writeNone, 0, nil, errLimit
	}
	c.next++
	id := c.next
	ch := make(chan rpcResponse, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	if params == nil {
		params = struct{}{}
	}
	st, err := c.writeChecked(ctx, rpcCallMsg{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}, func() error {
		if err := c.Err(); err != nil || check == nil {
			return err
		}
		return check(id)
	})
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		if c.overlap[1] == id {
			c.overlap = [2]uint64{}
		}
		c.mu.Unlock()
		return st, 0, nil, err
	}
	return st, id, ch, nil
}

func (c *client) Call(ctx context.Context, method string, params, out any) (writeStatus, error) {
	st, _, err := c.CallSeq(ctx, method, params, out)
	return st, err
}

func (c *client) CallSeq(ctx context.Context, method string, params, out any) (writeStatus, uint64, error) {
	st, id, ch, err := c.startCall(ctx, method, params, nil)
	if err != nil {
		return st, 0, err
	}
	var res rpcResponse
	select {
	case res = <-ch:
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return writeComplete, 0, errors.Join(driver.ErrDeliveryUnknown, ctx.Err())
	case <-c.conn.Done():
		if !c.replyClaimed(id) {
			return writeComplete, 0, errors.Join(driver.ErrDeliveryUnknown, c.Err())
		}
		res = <-ch
	}
	if res.err != nil {
		return writeComplete, res.afterSeq, res.err
	}
	if raw, ok := out.(*json.RawMessage); ok && raw != nil {
		*raw = res.result
		return writeComplete, res.afterSeq, nil
	}
	if out != nil && len(res.result) > 0 {
		if err := json.Unmarshal(res.result, out); err != nil {
			return writeComplete, res.afterSeq, errors.Join(driver.ErrDeliveryUnknown, errProtocol)
		}
	}
	return writeComplete, res.afterSeq, nil
}

func (c *client) writeChecked(ctx context.Context, msg any, check func() error) (writeStatus, error) {
	return c.conn.WriteChecked(ctx, msg, check)
}

func (c *client) readLoop() {
	s := stdiorpc.FrameScanner(c.conn.Out(), maxFrame, true, errProtocol)
	for s.Scan() {
		line := bytes.TrimSpace(s.Bytes())
		if len(line) == 0 {
			continue
		}
		if err := c.handleFrame(line); err != nil {
			c.stop(err)
			return
		}
	}
	if err := s.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			c.stop(errLimit)
		} else {
			c.stop(errProtocol)
		}
		return
	}
	c.stop(errClientClosed)
}

func (c *client) handleFrame(line []byte) error {
	// Stamp frame reception order immediately after the full line is read,
	// before expensive UTF-8/JSON decoding, without altering recvSeq/afterSeq.
	c.mu.Lock()
	c.frameSeq++
	frameSeq := c.frameSeq
	c.mu.Unlock()

	if !utf8.Valid(line) {
		return errProtocol
	}
	var env struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
		Result  json.RawMessage `json:"result"`
		Error   *struct {
			Code int64 `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(line, &env) != nil || env.JSONRPC != "2.0" {
		return errProtocol
	}

	if env.Method != "" {
		ev := rpcEvent{FrameSeq: frameSeq, Method: env.Method, Params: bytes.Clone(env.Params)}
		var req *rpcRequest
		if len(env.ID) > 0 && string(env.ID) != "null" {
			k, ok := stdiorpc.IDKey(env.ID)
			if !ok {
				return errProtocol
			}
			req = &rpcRequest{c: c, id: bytes.Clone(env.ID), key: k}
			ev.Request = req
		}
		cfgUpdate := false
		if req == nil && env.Method == "session/update" {
			ev.Update, cfgUpdate = parseSessionUpdate(ev.Params)
		}
		c.mu.Lock()
		if c.stopped {
			c.mu.Unlock()
			return nil
		}
		if req != nil {
			if _, dup := c.requests[req.key]; dup || len(c.requests) >= maxPending {
				c.mu.Unlock()
				return errProtocol
			}
		}
		if c.queue.Len() >= maxQueue || c.queue.Bytes()+len(ev.Params) > maxEventBytes {
			c.mu.Unlock()
			return errLimit
		}
		if req != nil {
			c.requests[req.key] = req
		}
		c.recvSeq++
		ev.Seq = c.recvSeq
		if cfgUpdate {
			c.configRecvSeq = ev.Seq
		}
		c.queue.Push(ev, len(ev.Params))
		c.signalWakeLocked()
		c.mu.Unlock()
		return nil
	}

	// Response to our outbound request.
	if len(env.ID) == 0 {
		return errProtocol
	}
	id, err := strconv.ParseUint(string(env.ID), 10, 64)
	if err != nil {
		return errProtocol
	}
	var resp rpcResponse
	trimmedResult := bytes.TrimSpace(env.Result)
	hasResult := len(trimmedResult) > 0 && !bytes.Equal(trimmedResult, []byte("null"))
	switch {
	case env.Error != nil && !hasResult:
		resp.err = &remoteError{Code: env.Error.Code}
	case env.Error == nil && len(trimmedResult) > 0:
		resp.result = bytes.Clone(env.Result)
	default:
		return errProtocol
	}
	c.mu.Lock()
	ch, ok := c.pending[id]
	if ok {
		// A prompt reply splits the otherwise unkeyed stream. Put the first
		// reply of the pair in wire order with chunks, usage and reverse RPCs.
		// Both observers wait past this boundary, even for back-to-back replies.
		if id == c.overlap[0] || id == c.overlap[1] {
			if c.queue.Len() >= maxQueue {
				c.mu.Unlock()
				return errLimit
			}
			c.overlap = [2]uint64{}
			c.recvSeq++
			c.queue.Push(rpcEvent{Seq: c.recvSeq, promptReply: id}, 0)
			c.signalWakeLocked()
		}
		delete(c.pending, id)
		resp.afterSeq = c.recvSeq
		ch <- resp
	}
	c.mu.Unlock()
	return nil
}

func parseSessionUpdate(params json.RawMessage) (sessionUpdate, bool) {
	var env struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			SessionUpdate string `json:"sessionUpdate"`
			Content       struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"update"`
	}
	if json.Unmarshal(params, &env) == nil {
		kind := env.Update.SessionUpdate
		su := sessionUpdate{
			SessionID: env.SessionID,
			Kind:      kind,
		}
		if (kind == "agent_message_chunk" || kind == "agent_thought_chunk") &&
			(env.Update.Content.Type == "" || env.Update.Content.Type == "text") {
			su.Text = env.Update.Content.Text
		}
		return su, kind == "config_option_update"
	}
	// Fallback when update.content is a non-object (e.g. tool_call_update array)
	// or malformed; fail closed as a possible config update if the envelope itself
	// cannot be parsed.
	var head struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			SessionUpdate string `json:"sessionUpdate"`
		} `json:"update"`
	}
	if json.Unmarshal(params, &head) != nil {
		return sessionUpdate{}, true
	}
	return sessionUpdate{
		SessionID: head.SessionID,
		Kind:      head.Update.SessionUpdate,
	}, head.Update.SessionUpdate == "config_option_update"
}

func (c *client) dequeueLocked() rpcEvent {
	ev := c.queue.Peek()
	return c.queue.Pop(len(ev.Params), 64)
}

func (c *client) pumpLoop() {
	defer func() {
		c.mu.Lock()
		c.queue.Clear()
		c.mu.Unlock()
		close(c.events)
	}()
	for {
		c.mu.Lock()
		for c.queue.Len() == 0 && !c.stopped {
			c.mu.Unlock()
			select {
			case <-c.wake:
			case <-c.conn.Done():
			case <-c.conn.Discard():
				return
			}
			c.mu.Lock()
		}
		if (c.stopped && c.Err() != errClientClosed) || c.queue.Len() == 0 {
			c.mu.Unlock()
			return
		}
		ev := c.dequeueLocked()
		var stopCh <-chan struct{}
		if !c.stopped {
			stopCh = c.conn.Done()
		}
		c.mu.Unlock()

		for {
			select {
			case c.events <- ev:
				goto next
			case <-c.conn.Discard():
				return
			case <-stopCh:
				if c.Err() != errClientClosed {
					return
				}
				stopCh = nil
			}
		}
	next:
	}
}
