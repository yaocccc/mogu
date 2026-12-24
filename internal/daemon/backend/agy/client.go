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

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const (
	maxFrame     = 16 << 20
	maxPending   = 64
	maxQueue     = 256
	writeTimeout = 15 * time.Second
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

type rpcEvent struct {
	Seq     uint64
	Method  string
	Params  json.RawMessage
	Request *rpcRequest
}

type rpcRequest struct {
	c   *client
	id  json.RawMessage
	key string
}

func (r *rpcRequest) Reply(ctx context.Context, result any) error {
	_, err := r.ReplyChecked(ctx, result, nil)
	return err
}

func (r *rpcRequest) ReplyChecked(ctx context.Context, result any, onWrite func() error) (writeStatus, error) {
	return r.replyChecked(ctx, map[string]any{"jsonrpc": "2.0", "id": r.id, "result": result}, onWrite)
}

func (r *rpcRequest) CancelPermission(ctx context.Context) error {
	_, err := r.CancelPermissionChecked(ctx, nil)
	return err
}

func (r *rpcRequest) CancelPermissionChecked(ctx context.Context, onWrite func() error) (writeStatus, error) {
	return r.ReplyChecked(ctx, map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}, onWrite)
}

func (r *rpcRequest) Reject(ctx context.Context, code int) error {
	msg := "request declined"
	if code == -32601 {
		msg = "method not found"
	}
	_, err := r.replyChecked(ctx, map[string]any{
		"jsonrpc": "2.0",
		"id":      r.id,
		"error":   map[string]any{"code": code, "message": msg},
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
	resume bool
	close  bool
}

type client struct {
	cmd    *exec.Cmd
	in     *os.File
	out    io.ReadCloser
	stderr io.ReadCloser

	gate   chan struct{}
	events chan rpcEvent
	done   chan struct{}

	mu       sync.Mutex
	next     uint64
	recvSeq  uint64
	pending  map[uint64]chan rpcResponse
	requests map[string]*rpcRequest
	queue    []rpcEvent
	wake     chan struct{}
	err      error

	caps        agentCaps
	authMethods []string

	closeOnce  sync.Once
	killOnce   sync.Once
	cleanupErr error
	wg         sync.WaitGroup
}

func startClient(ctx context.Context, cfg clientConfig) (*client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	args := []string{"acp"}
	hasDisableTelemetry := slices.Contains(cfg.ExtraArgs, "--disable-telemetry")
	if !hasDisableTelemetry {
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
	if err := configureProc(cmd); err != nil {
		return nil, err
	}
	inPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	inFile, ok := inPipe.(*os.File)
	if !ok {
		_ = inPipe.Close()
		return nil, errors.New("agy acp stdin pipe does not support deadlines")
	}
	outPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = inFile.Close()
		return nil, err
	}
	errPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = inFile.Close()
		_ = outPipe.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = inFile.Close()
		_ = outPipe.Close()
		_ = errPipe.Close()
		return nil, err
	}

	c := &client{
		cmd:      cmd,
		in:       inFile,
		out:      outPipe,
		stderr:   errPipe,
		gate:     make(chan struct{}, 1),
		events:   make(chan rpcEvent, 32),
		done:     make(chan struct{}),
		pending:  map[uint64]chan rpcResponse{},
		requests: map[string]*rpcRequest{},
		wake:     make(chan struct{}, 1),
	}
	c.gate <- struct{}{}

	c.wg.Add(4)
	go func() { defer c.wg.Done(); _, _ = io.Copy(io.Discard, c.stderr) }()
	go func() { defer c.wg.Done(); c.readLoop() }()
	go func() { defer c.wg.Done(); c.pumpLoop() }()
	go func() { defer c.wg.Done(); observeExit(c); c.stop(errClientClosed) }()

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
		SessionCaps map[string]json.RawMessage `json:"sessionCapabilities"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return agentCaps{}
	}
	supports := func(k string) bool {
		v, ok := body.SessionCaps[k]
		if !ok || len(v) == 0 {
			return false
		}
		trimmed := bytes.TrimSpace(v)
		return bytes.Equal(trimmed, []byte("true")) || (len(trimmed) > 0 && trimmed[0] == '{')
	}
	return agentCaps{
		resume: supports("resume"),
		close:  supports("close"),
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

func (c *client) stop(err error) {
	c.mu.Lock()
	if c.err == nil {
		c.err = err
		close(c.done)
		for id, ch := range c.pending {
			ch <- rpcResponse{err: err}
			delete(c.pending, id)
		}
		clear(c.requests)
		c.signalWakeLocked()
	}
	c.mu.Unlock()
}

func (c *client) signalWakeLocked() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *client) kill() {
	c.killOnce.Do(func() { c.cleanupErr = killGroup(c.cmd) })
}

func (c *client) Close() error {
	c.closeOnce.Do(func() {
		c.stop(errClientClosed)
		_ = c.in.Close()
		c.kill()
		_ = c.out.Close()
		_ = c.stderr.Close()
		c.wg.Wait()
		_ = c.cmd.Wait()
	})
	return c.cleanupErr
}

func (c *client) Notify(ctx context.Context, method string, params any) (writeStatus, error) {
	if params == nil {
		params = struct{}{}
	}
	return c.writeChecked(ctx, map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	}, nil)
}

// StartCall writes one JSON-RPC request, closes barrier (if non-nil) once the
// write completes or is ruled out, and returns a one-shot response channel
// without waiting for the peer's response.
func (c *client) StartCall(ctx context.Context, method string, params any, barrier chan<- struct{}) (writeStatus, <-chan rpcResponse, error) {
	st, _, ch, err := c.startCall(ctx, method, params, barrier)
	return st, ch, err
}

func (c *client) startCall(ctx context.Context, method string, params any, barrier chan<- struct{}) (writeStatus, uint64, <-chan rpcResponse, error) {
	signal := func() {
		if barrier != nil {
			close(barrier)
			barrier = nil
		}
	}
	defer signal()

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
	st, err := c.writeChecked(ctx, map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}, func() error {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.err
	})
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		signal()
		return st, 0, nil, err
	}
	signal()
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
		return writeComplete, 0, errors.Join(driver.ErrDeliveryUnknown, c.Err())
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
		ev := rpcEvent{Method: env.Method, Params: bytes.Clone(env.Params)}
		if len(env.ID) > 0 && string(env.ID) != "null" {
			k, ok := idKey(env.ID)
			if !ok {
				return errProtocol
			}
			req := &rpcRequest{c: c, id: bytes.Clone(env.ID), key: k}
			c.mu.Lock()
			if c.err != nil {
				c.mu.Unlock()
				return nil
			}
			if _, dup := c.requests[k]; dup || len(c.requests) >= maxPending {
				c.mu.Unlock()
				return errProtocol
			}
			c.requests[k] = req
			ev.Request = req
			if len(c.queue) >= maxQueue {
				c.mu.Unlock()
				return errLimit
			}
			c.recvSeq++
			ev.Seq = c.recvSeq
			c.queue = append(c.queue, ev)
			c.signalWakeLocked()
			c.mu.Unlock()
			return nil
		}
		c.mu.Lock()
		if c.err != nil {
			c.mu.Unlock()
			return nil
		}
		if len(c.queue) >= maxQueue {
			c.mu.Unlock()
			return errLimit
		}
		c.recvSeq++
		ev.Seq = c.recvSeq
		c.queue = append(c.queue, ev)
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

func (c *client) pumpLoop() {
	defer close(c.events)
	for {
		c.mu.Lock()
		for len(c.queue) == 0 && c.err == nil {
			c.mu.Unlock()
			select {
			case <-c.wake:
			case <-c.done:
			}
			c.mu.Lock()
		}
		if len(c.queue) == 0 {
			c.mu.Unlock()
			return
		}
		ev := c.queue[0]
		c.queue = c.queue[1:]
		c.mu.Unlock()

		select {
		case c.events <- ev:
		case <-c.done:
			return
		}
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
