package agy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend/procutil"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const (
	maxFrame      = 16 << 20
	maxPending    = 64
	maxQueue      = 256
	maxEventBytes = 32 << 20
	writeTimeout  = 15 * time.Second
	drainTimeout  = time.Second
	closeTimeout  = 5 * time.Second
)

var (
	errClientClosed = errors.New("agy acp client closed")
	errProtocol     = errors.New("agy acp protocol violation")
	errLimit        = errors.New("agy acp limit exceeded")
	errAuthRequired = errors.New("agy authentication required")
)

type writeStatus uint8

const (
	writeNone writeStatus = iota
	writePartial
	writeComplete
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
	_, err := r.CancelPermissionChecked(ctx, nil)
	return err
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
	_, err := r.CancelElicitationChecked(ctx, nil)
	return err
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
	_, err := r.replyChecked(ctx, rpcErrorMsg{
		JSONRPC: "2.0",
		ID:      r.id,
		Error:   rpcErrObj{Code: code, Message: msg},
	}, nil)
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
	Bin        string
	Dir        string
	ExtraArgs  []string
	GeminiDir  string
	AppDataDir string
	Env        []string
}

type agentCaps struct {
	image  bool
	resume bool
	close  bool
}

type client struct {
	cmd *exec.Cmd
	in  *os.File
	out *os.File

	gate    chan struct{}
	events  chan rpcEvent
	done    chan struct{}
	discard chan struct{}
	reaped  chan struct{}

	mu            sync.Mutex
	next          uint64
	frameSeq      uint64
	recvSeq       uint64
	configRecvSeq uint64
	pending       map[uint64]chan rpcResponse
	requests      map[string]*rpcRequest
	queue         []rpcEvent
	queueHead     int
	queueBytes    int
	wake          chan struct{}
	stopped       bool
	err           error

	caps        agentCaps
	authMethods []string

	closeOnce  sync.Once
	stopOnce   sync.Once
	killOnce   sync.Once
	cleanupErr error
	wg         sync.WaitGroup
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
	if err := procutil.SetGroup(cmd); err != nil {
		return nil, err
	}
	// Use real descriptors: no exec-owned copier goroutine to hang on a descendant.
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer inR.Close()
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inW.Close()
		return nil, err
	}
	defer outW.Close()
	cmd.Stdin = inR
	cmd.Stdout = outW // nil Stderr sends native diagnostics directly to the null device.
	if err := cmd.Start(); err != nil {
		_ = inW.Close()
		_ = outR.Close()
		return nil, err
	}
	_ = inR.Close()
	_ = outW.Close()

	c := &client{
		cmd:      cmd,
		in:       inW,
		out:      outR,
		gate:     make(chan struct{}, 1),
		events:   make(chan rpcEvent, 32),
		done:     make(chan struct{}),
		discard:  make(chan struct{}),
		reaped:   make(chan struct{}),
		pending:  map[uint64]chan rpcResponse{},
		requests: map[string]*rpcRequest{},
		wake:     make(chan struct{}, 1),
	}
	c.gate <- struct{}{}

	c.wg.Go(c.readLoop)
	c.wg.Go(c.pumpLoop)
	go c.reap()

	// Negotiate ACP v1 with strict client capabilities (no host fs/terminal callbacks).
	var initRes struct {
		ProtocolVersion   int             `json:"protocolVersion"`
		AgentCapabilities json.RawMessage `json:"agentCapabilities"`
		AuthMethods       []struct {
			ID string `json:"id"`
		} `json:"authMethods"`
	}
	_, err = c.Call(ctx, "initialize", map[string]any{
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
		_ = c.Close()
		return nil, err
	}
	if initRes.ProtocolVersion != 1 {
		_ = c.Close()
		return nil, fmt.Errorf("%w: unsupported ACP protocolVersion %d", errProtocol, initRes.ProtocolVersion)
	}
	c.caps = parseAgentCaps(initRes.AgentCapabilities)
	for _, m := range initRes.AuthMethods {
		if m.ID != "" {
			c.authMethods = append(c.authMethods, m.ID)
		}
	}
	return c, nil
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

func (c *client) hasAuthMethod(id string) bool {
	return slices.Contains(c.authMethods, id)
}

func (c *client) Events() <-chan rpcEvent { return c.events }
func (c *client) Done() <-chan struct{}   { return c.done }
func (c *client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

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
	if c.err != nil {
		return false
	}
	_, ok := c.pending[id]
	return ok
}

func (c *client) stop(err error) {
	c.stopOnce.Do(func() {
		c.mu.Lock()
		if c.err == nil || (c.err == errClientClosed && err != errClientClosed) {
			c.err = err
		}
		c.stopped = true
		if c.done != nil {
			close(c.done)
		}
		for id, ch := range c.pending {
			ch <- rpcResponse{err: c.err}
			delete(c.pending, id)
		}
		clear(c.requests)
		c.signalWakeLocked()
		c.mu.Unlock()
		c.kill()
		if c.in != nil {
			_ = c.in.Close()
		}
		if c.out != nil {
			_ = c.out.Close()
		}
	})
}

func (c *client) signalWakeLocked() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *client) kill() {
	c.killOnce.Do(func() { c.cleanupErr = procutil.KillGroup(c.cmd) })
}

func (c *client) reap() {
	if err := procutil.ObserveExit(c.cmd.Process.Pid, c.done); err != nil {
		c.stop(errClientClosed)
	}
	// The unreaped leader still pins the process group ID. Reject new writes and
	// stop inherited descendants promptly, while letting readLoop drain buffered
	// tail replies and notifications before done closes.
	c.mu.Lock()
	if c.err == nil {
		c.err = errClientClosed
	}
	c.mu.Unlock()
	_ = c.in.Close()
	c.kill()
	select {
	case <-c.done:
	case <-time.After(drainTimeout):
		c.stop(errClientClosed)
	}
	_ = c.cmd.Wait()
	close(c.reaped)
}

func (c *client) Close() error {
	c.closeOnce.Do(func() {
		if c.discard != nil {
			close(c.discard)
		}
		c.stop(errClientClosed)
		if c.reaped != nil {
			select {
			case <-c.reaped:
			case <-time.After(closeTimeout):
				c.cleanupErr = errors.Join(c.cleanupErr, procutil.ErrCleanup)
			}
		}
		c.wg.Wait()
	})
	return c.cleanupErr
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
	if c.err != nil {
		err := c.err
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
	case <-c.done:
		select {
		case res = <-ch:
		default:
			return writeComplete, 0, errors.Join(driver.ErrDeliveryUnknown, c.Err())
		}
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
	select {
	case <-ctx.Done():
		return writeNone, ctx.Err()
	case <-c.done:
		return writeNone, c.Err()
	case <-c.gate:
	}
	defer func() { c.gate <- struct{}{} }()
	if err := ctx.Err(); err != nil {
		return writeNone, err
	}
	if err := c.Err(); err != nil {
		return writeNone, err
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return writeNone, errProtocol
	}
	if len(b) >= maxFrame {
		return writeNone, errLimit
	}
	b = append(b, '\n')
	if err := ctx.Err(); err != nil {
		return writeNone, err
	}
	if check != nil {
		if err := check(); err != nil {
			return writeNone, err
		}
	}
	end := time.Now().Add(writeTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(end) {
		end = d
	}
	if c.in.SetWriteDeadline(end) != nil {
		return writeNone, errClientClosed
	}
	cancelled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = c.in.SetWriteDeadline(time.Now()); close(cancelled) })
	n, err := c.in.Write(b)
	if !stop() {
		<-cancelled
	}
	_ = c.in.SetWriteDeadline(time.Time{})
	if err != nil || n != len(b) {
		c.stop(errClientClosed)
		writeErr := errors.Join(errClientClosed, err, ctx.Err())
		if n > 0 {
			if n < len(b) {
				return writePartial, errors.Join(driver.ErrDeliveryUnknown, writeErr)
			}
			return writeComplete, errors.Join(driver.ErrDeliveryUnknown, writeErr)
		}
		return writeNone, writeErr
	}
	return writeComplete, nil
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
			return 0, nil, errProtocol
		}
		scanned = len(data)
		return 0, nil, nil
	})
	return s
}

func (c *client) readLoop() {
	s := frameScanner(c.out)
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
			k, ok := idKey(env.ID)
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
		if c.queueLenLocked() >= maxQueue || c.queueBytes+len(ev.Params) > maxEventBytes {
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
		c.queue = append(c.queue, ev)
		c.queueBytes += len(ev.Params)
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
	resp.afterSeq = c.recvSeq
	ch, ok := c.pending[id]
	if ok {
		delete(c.pending, id)
	}
	c.mu.Unlock()
	if ok {
		ch <- resp
	}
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

func (c *client) queueLenLocked() int { return len(c.queue) - c.queueHead }

func (c *client) dequeueLocked() rpcEvent {
	ev := c.queue[c.queueHead]
	c.queue[c.queueHead] = rpcEvent{}
	c.queueHead++
	c.queueBytes -= len(ev.Params)
	if c.queueHead == len(c.queue) {
		if cap(c.queue) > 64 {
			c.queue = nil
		} else {
			c.queue = c.queue[:0]
		}
		c.queueHead = 0
	} else if c.queueHead >= cap(c.queue)/2 {
		n := copy(c.queue, c.queue[c.queueHead:])
		clear(c.queue[n:])
		c.queue, c.queueHead = c.queue[:n], 0
	}
	return ev
}

func (c *client) pumpLoop() {
	defer func() {
		c.mu.Lock()
		clear(c.queue)
		c.queue, c.queueHead, c.queueBytes = nil, 0, 0
		c.mu.Unlock()
		close(c.events)
	}()
	for {
		c.mu.Lock()
		for c.queueLenLocked() == 0 && !c.stopped {
			c.mu.Unlock()
			select {
			case <-c.wake:
			case <-c.done:
			case <-c.discard:
				return
			}
			c.mu.Lock()
		}
		if (c.stopped && c.err != errClientClosed) || c.queueLenLocked() == 0 {
			c.mu.Unlock()
			return
		}
		ev := c.dequeueLocked()
		var stopCh <-chan struct{}
		if !c.stopped {
			stopCh = c.done
		}
		c.mu.Unlock()

		for {
			select {
			case c.events <- ev:
				goto next
			case <-c.discard:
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
