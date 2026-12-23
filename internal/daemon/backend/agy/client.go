package agy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	ProtocolVersion = 1

	maxFrame      = 16 << 20
	maxPending    = 64
	maxEvents     = 4096
	maxEventBytes = 32 << 20
)

var (
	ErrClosed   = errors.New("agy acp disconnected")
	ErrProtocol = errors.New("invalid agy acp frame")
	ErrLimit    = errors.New("agy acp limit exceeded")
	ErrStale    = errors.New("agy acp reverse request no longer pending")
	ErrUnknown  = errors.New("agy acp request delivery or result unknown")
	ErrVersion  = errors.New("unsupported agy acp protocol version")

	errNeedDrain = errors.New("agy acp drain pending before write")
)

// WriteStatus distinguishes zero-byte non-writes from partial (short) writes
// and complete frame writes on the outbound pipe.
type WriteStatus uint8

const (
	WriteNone WriteStatus = iota
	WritePartial
	WriteComplete
)

// CallMeta records causal stdout ordering metadata for a received RPC response.
type CallMeta struct {
	EventsBefore uint64
	FrameSeq     uint64
}

// RemoteError exposes only sanitized JSON-RPC error codes and classifications.
// Raw backend messages, local paths, tokens, and stderr output never leave.
type RemoteError struct {
	Code             int64
	AuthRequired     bool
	SessionNotFound  bool
	MethodNotFound   bool
	InvalidParams    bool
	RequestCancelled bool
}

func (e *RemoteError) Error() string { return fmt.Sprintf("agy acp error %d", e.Code) }

func classifyRemoteError(code int64) *RemoteError {
	return &RemoteError{
		Code:             code,
		AuthRequired:     code == -32000,
		SessionNotFound:  code == -32002,
		MethodNotFound:   code == -32601,
		InvalidParams:    code == -32602,
		RequestCancelled: code == -32800,
	}
}

type Config struct {
	Bin  string
	Dir  string
	Home string
	Args []string
	Env  []string
}

type AgentInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Version string `json:"version"`
}

type AuthMethod struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type,omitempty"`
}

type AgentCapabilities struct {
	LoadSession           bool
	PromptImage           bool
	PromptAudio           bool
	PromptEmbeddedContext bool
	MCPHTTP               bool
	MCPSSE                bool
	SessionList           bool
	SessionResume         bool
	SessionClose          bool
	SessionOptions        bool
	SessionDelete         bool
	SessionTitle          bool
	AdditionalDirectories bool
}

type Client struct {
	cmd                *exec.Cmd
	in, out, errPipe   *os.File
	done, reaped       chan struct{}
	stderrDone         chan struct{}
	discard            chan struct{}
	events             chan Event
	incoming           chan Event
	gate               chan struct{}
	mu                 sync.Mutex
	next               int64
	frameSeq           uint64
	received           uint64
	pending            map[int64]*pendingCall
	late               map[int64]func(json.RawMessage, CallMeta, error)
	answered           map[int64]struct{}
	requests           map[string]*Request
	seen               map[string]struct{}
	err, cleanupErr    error
	stderrActive       atomic.Bool
	stopOnce, killOnce sync.Once
	discardOnce        sync.Once

	info    AgentInfo
	caps    AgentCapabilities
	auth    []AuthMethod
	version int
}

type pendingCall struct {
	reply   chan response
	writing bool
}

type response struct {
	result   json.RawMessage
	err      *RemoteError
	received uint64
	seq      uint64
}

func Start(ctx context.Context, cfg Config) (*Client, error) {
	if cfg.Bin == "" || (!filepath.IsAbs(cfg.Bin) && filepath.Base(cfg.Bin) != cfg.Bin) || !filepath.IsAbs(cfg.Dir) || (cfg.Home != "" && !filepath.IsAbs(cfg.Home)) {
		return nil, errors.New("invalid agy acp configuration")
	}
	checkedArgs, err := StartupArgs(cfg.Args)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmdArgs := append([]string{"acp"}, checkedArgs...)
	cmd := exec.Command(cfg.Bin, cmdArgs...)
	if err := configureProc(cmd); err != nil {
		return nil, err
	}
	cmd.Dir = cfg.Dir
	env := cfg.Env
	if env == nil {
		env = cmd.Environ()
	}
	for _, v := range env {
		if strings.HasPrefix(v, "MOGU_") || strings.HasPrefix(v, "PI_") || strings.HasPrefix(v, "CODEX_HOME=") {
			continue
		}
		if cfg.Home != "" && strings.HasPrefix(v, "HOME=") {
			continue
		}
		cmd.Env = append(cmd.Env, v)
	}
	if cfg.Home != "" {
		cmd.Env = append(cmd.Env, "HOME="+cfg.Home)
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, errors.New("cannot create agy acp pipes")
	}
	defer inR.Close()
	outR, outW, err := os.Pipe()
	if err != nil {
		inW.Close()
		return nil, errors.New("cannot create agy acp pipes")
	}
	defer outW.Close()
	errR, errW, err := os.Pipe()
	if err != nil {
		inW.Close()
		outR.Close()
		return nil, errors.New("cannot create agy acp pipes")
	}
	defer errW.Close()
	cmd.Stdin = inR
	cmd.Stdout = outW
	cmd.Stderr = errW
	if err := cmd.Start(); err != nil {
		inW.Close()
		outR.Close()
		errR.Close()
		return nil, errors.New("cannot start agy acp")
	}
	_ = inR.Close()
	_ = outW.Close()
	_ = errW.Close()

	c := &Client{
		cmd: cmd, in: inW, out: outR, errPipe: errR,
		done: make(chan struct{}), reaped: make(chan struct{}),
		stderrDone: make(chan struct{}),
		discard:    make(chan struct{}), gate: make(chan struct{}, 1),
		events: make(chan Event), incoming: make(chan Event),
		pending:  make(map[int64]*pendingCall),
		late:     make(map[int64]func(json.RawMessage, CallMeta, error)),
		answered: make(map[int64]struct{}),
		requests: make(map[string]*Request),
		seen:     make(map[string]struct{}),
	}
	c.gate <- struct{}{}
	go c.drainStderr()
	go c.pump()
	go c.read()
	go c.reap()

	initCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var initRes struct {
		ProtocolVersion   int             `json:"protocolVersion"`
		AgentCapabilities json.RawMessage `json:"agentCapabilities"`
		AgentInfo         AgentInfo       `json:"agentInfo"`
		AuthMethods       []AuthMethod    `json:"authMethods"`
	}
	initParams := map[string]any{
		"protocolVersion": ProtocolVersion,
		"clientCapabilities": map[string]any{
			"terminal": false,
			"fs": map[string]bool{
				"readTextFile":  false,
				"writeTextFile": false,
			},
		},
		"clientInfo": map[string]string{
			"name":    "mogu",
			"version": "1",
		},
	}
	_, err = c.Call(initCtx, "initialize", initParams, &initRes)
	if err == nil && initRes.ProtocolVersion != ProtocolVersion {
		err = ErrVersion
	}
	if err == nil {
		c.version = initRes.ProtocolVersion
		c.info = initRes.AgentInfo
		c.auth = slices.Clone(initRes.AuthMethods)
		c.caps = parseAgentCapabilities(initRes.AgentCapabilities)
	}
	if err != nil {
		if cerr := c.Close(); cerr != nil {
			return c, errors.Join(err, cerr)
		}
		return nil, err
	}
	return c, nil
}

// drainStderr continuously drains native stderr in fixed chunks so diagnostics
// can never block stdout replies, without retaining or logging sensitive text.
func (c *Client) drainStderr() {
	defer close(c.stderrDone)
	buf := make([]byte, 8192)
	for {
		n, err := c.errPipe.Read(buf)
		if n > 0 {
			c.stderrActive.Store(true)
			clear(buf[:n])
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				_ = err
			}
			return
		}
	}
}

func parseAgentCapabilities(raw json.RawMessage) AgentCapabilities {
	var wire struct {
		LoadSession        bool `json:"loadSession"`
		PromptCapabilities struct {
			Image           bool `json:"image"`
			Audio           bool `json:"audio"`
			EmbeddedContext bool `json:"embeddedContext"`
		} `json:"promptCapabilities"`
		MCPCapabilities struct {
			HTTP bool `json:"http"`
			SSE  bool `json:"sse"`
		} `json:"mcpCapabilities"`
		SessionCapabilities map[string]json.RawMessage `json:"sessionCapabilities"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &wire) != nil {
		return AgentCapabilities{}
	}
	hasObj := func(k string) bool {
		v, ok := wire.SessionCapabilities[k]
		return ok && len(v) > 0 && string(v) != "null" && v[0] == '{'
	}
	return AgentCapabilities{
		LoadSession:           wire.LoadSession,
		PromptImage:           wire.PromptCapabilities.Image,
		PromptAudio:           wire.PromptCapabilities.Audio,
		PromptEmbeddedContext: wire.PromptCapabilities.EmbeddedContext,
		MCPHTTP:               wire.MCPCapabilities.HTTP,
		MCPSSE:                wire.MCPCapabilities.SSE,
		SessionList:           hasObj("list"),
		SessionResume:         hasObj("resume"),
		SessionClose:          hasObj("close"),
		SessionOptions:        hasObj("options"),
		SessionDelete:         hasObj("delete"),
		SessionTitle:          hasObj("title"),
		AdditionalDirectories: hasObj("additionalDirectories"),
	}
}

func (c *Client) Info() AgentInfo                 { return c.info }
func (c *Client) Capabilities() AgentCapabilities { return c.caps }
func (c *Client) AuthMethods() []AuthMethod       { return slices.Clone(c.auth) }
func (c *Client) Done() <-chan struct{}           { return c.done }
func (c *Client) Events() <-chan Event            { return c.events }
func (c *Client) Err() error                      { c.mu.Lock(); defer c.mu.Unlock(); return c.err }
func (c *Client) FrameSeq() uint64                { c.mu.Lock(); defer c.mu.Unlock(); return c.frameSeq }
func (c *Client) Received() uint64                { c.mu.Lock(); defer c.mu.Unlock(); return c.received }
func (c *Client) SawStderr() bool                 { return c.stderrActive.Load() }

// Drained verifies that a consumer has processed every ingress notification or
// request up to this moment and that no reverse request remains pending.
func (c *Client) Drained(processed uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err == nil && c.received == processed && len(c.requests) == 0
}

// RejectUnsupported explicitly declines reverse requests that Mogu did not
// advertise during initialize (such as fs/*, terminal/*, elicitation/create,
// or unknown methods). Returns handled=false for session/request_permission so
// permission policies can cancel or present it explicitly.
func RejectUnsupported(ctx context.Context, ev Event) (bool, error) {
	if ev.Request == nil {
		return false, nil
	}
	switch ev.Method {
	case "session/request_permission":
		return false, nil
	case "elicitation/create":
		// ACP v1 elicitation.md: unadvertised elicitation modes return -32602.
		return true, ev.Request.Reject(ctx, -32602)
	default:
		return true, ev.Request.Reject(ctx, -32601)
	}
}

func (c *Client) kill() { c.killOnce.Do(func() { c.cleanupErr = killGroup(c.cmd) }) }

func (c *Client) stop(err error) {
	c.stopOnce.Do(func() {
		c.mu.Lock()
		c.err = err
		close(c.done)
		c.mu.Unlock()
		c.kill()
		_ = c.in.Close()
		_ = c.out.Close()
		if c.errPipe != nil {
			_ = c.errPipe.Close()
		}
	})
}

func (c *Client) reap() {
	observeExit(c)
	c.mu.Lock()
	if c.err == nil {
		c.err = ErrClosed
	}
	c.mu.Unlock()
	_ = c.in.Close()
	c.kill()
	select {
	case <-c.done:
	case <-time.After(time.Second):
		c.stop(ErrClosed)
	}
	_ = c.cmd.Wait()
	_ = c.errPipe.Close()
	<-c.stderrDone
	close(c.reaped)
}

func (c *Client) Close() error {
	c.discardOnce.Do(func() { close(c.discard) })
	c.stop(ErrClosed)
	select {
	case <-c.reaped:
		return c.cleanupErr
	case <-time.After(5 * time.Second):
		return errors.New("agy acp process group cleanup uncertain")
	}
}

func (c *Client) Call(ctx context.Context, method string, params, result any) (bool, error) {
	return c.CallWritten(ctx, method, params, result, nil)
}

func (c *Client) CallFence(ctx context.Context, method string, params, result any) (bool, uint64, error) {
	status, meta, err := c.CallStatusFence(ctx, method, params, result)
	return status == WriteComplete, meta.EventsBefore, err
}

func (c *Client) CallStatusFence(ctx context.Context, method string, params, result any) (WriteStatus, CallMeta, error) {
	return c.CallStatusFenceLate(ctx, method, params, result, nil)
}

func (c *Client) CallStatusFenceLate(ctx context.Context, method string, params, result any, onLate func(json.RawMessage, CallMeta, error)) (WriteStatus, CallMeta, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var meta CallMeta
	st, err := c.callStatusWritten(ctx, method, params, result, nil, nil, &meta, onLate)
	return st, meta, err
}

func (c *Client) CallWritten(ctx context.Context, method string, params, result any, barrier chan<- struct{}) (bool, error) {
	st, err := c.CallStatusWritten(ctx, method, params, result, barrier)
	return st == WriteComplete, err
}

func (c *Client) CallStatusWritten(ctx context.Context, method string, params, result any, barrier chan<- struct{}) (WriteStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return c.callStatusWritten(ctx, method, params, result, barrier, nil, nil, nil)
}

// CallStreamWritten executes a long-lived request (such as session/prompt)
// without imposing a short control RPC timeout; cancellation is governed by ctx and Close.
func (c *Client) CallStreamWritten(ctx context.Context, method string, params, result any, barrier chan<- struct{}) (bool, error) {
	st, err := c.CallStreamStatusChecked(ctx, method, params, result, barrier, nil)
	return st == WriteComplete, err
}

// CallStreamStatusChecked executes a long-lived request with an optional pre-write
// check evaluated under the client's serialized write gate right before pipe write.
func (c *Client) CallStreamStatusChecked(ctx context.Context, method string, params, result any, barrier chan<- struct{}, preCheck func() error) (WriteStatus, error) {
	return c.callStatusWritten(ctx, method, params, result, barrier, preCheck, nil, nil)
}

func (c *Client) NotifyWritten(ctx context.Context, method string, params any, barrier chan<- struct{}) (bool, error) {
	st, err := c.NotifyStatusChecked(ctx, method, params, barrier, nil)
	return st == WriteComplete, err
}

func (c *Client) NotifyStatusChecked(ctx context.Context, method string, params any, barrier chan<- struct{}, preCheck func() error) (WriteStatus, error) {
	signal := func() {
		if barrier != nil {
			close(barrier)
			barrier = nil
		}
	}
	defer signal()
	if params == nil {
		params = struct{}{}
	}
	status, err := c.writeChecked(ctx, map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	}, preCheck)
	signal()
	return status, err
}

func (c *Client) CancelSession(ctx context.Context, sessionID string) (bool, error) {
	st, err := c.CancelSessionChecked(ctx, sessionID, nil)
	return st == WriteComplete, err
}

func (c *Client) CancelSessionChecked(ctx context.Context, sessionID string, preCheck func() error) (WriteStatus, error) {
	if sessionID == "" {
		return WriteNone, ErrProtocol
	}
	return c.NotifyStatusChecked(ctx, "session/cancel", map[string]string{"sessionId": sessionID}, nil, preCheck)
}

func (c *Client) callStatusWritten(ctx context.Context, method string, params, result any, barrier chan<- struct{}, preCheck func() error, meta *CallMeta, onLate func(json.RawMessage, CallMeta, error)) (WriteStatus, error) {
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
		return WriteNone, err
	}
	if len(c.pending) >= maxPending {
		c.mu.Unlock()
		return WriteNone, ErrLimit
	}
	c.next++
	id := c.next
	ch := make(chan response, 1)
	call := &pendingCall{reply: ch}
	c.pending[id] = call
	c.mu.Unlock()
	cleanupPending := true
	defer func() {
		if cleanupPending {
			c.mu.Lock()
			delete(c.pending, id)
			c.mu.Unlock()
		}
	}()

	if params == nil {
		params = struct{}{}
	}
	status, err := c.writeChecked(ctx, map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}, func() error {
		if preCheck != nil {
			if err := preCheck(); err != nil {
				return err
			}
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.err != nil {
			return c.err
		}
		call.writing = true
		return nil
	})
	if err != nil {
		if errors.Is(err, errNeedDrain) && status == WriteNone {
			barrier = nil
			return status, err
		}
		signal()
		return status, err
	}
	signal()
	var res response
	select {
	case res = <-ch:
	case <-ctx.Done():
		err = ctx.Err()
	case <-c.done:
		err = c.Err()
	}
	if err != nil {
		c.mu.Lock()
		select {
		case res = <-ch:
			delete(c.pending, id)
			cleanupPending = false
			c.mu.Unlock()
		default:
			delete(c.pending, id)
			cleanupPending = false
			if onLate != nil && c.err == nil {
				if len(c.late) < maxPending {
					c.late[id] = onLate
				} else {
					c.mu.Unlock()
					c.stop(ErrLimit)
					return WriteComplete, errors.Join(ErrUnknown, err)
				}
			}
			c.mu.Unlock()
			return WriteComplete, errors.Join(ErrUnknown, err)
		}
	}
	if meta != nil {
		*meta = CallMeta{EventsBefore: res.received, FrameSeq: res.seq}
	}
	if res.err != nil {
		return WriteComplete, res.err
	}
	if raw, ok := result.(*json.RawMessage); ok && raw != nil {
		*raw = res.result
		return WriteComplete, nil
	}
	if result != nil && json.Unmarshal(res.result, result) != nil {
		return WriteComplete, errors.Join(ErrUnknown, ErrProtocol)
	}
	return WriteComplete, nil
}

func (c *Client) writeChecked(ctx context.Context, msg any, check func() error) (WriteStatus, error) {
	select {
	case <-ctx.Done():
		return WriteNone, ctx.Err()
	case <-c.done:
		return WriteNone, c.Err()
	case <-c.gate:
	}
	defer func() { c.gate <- struct{}{} }()
	if err := ctx.Err(); err != nil {
		return WriteNone, err
	}
	if err := c.Err(); err != nil {
		return WriteNone, err
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return WriteNone, ErrProtocol
	}
	if len(b) >= maxFrame {
		return WriteNone, ErrLimit
	}
	b = append(b, '\n')
	if err := ctx.Err(); err != nil {
		return WriteNone, err
	}
	if check != nil {
		if err := check(); err != nil {
			return WriteNone, err
		}
	}
	end := time.Now().Add(15 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(end) {
		end = d
	}
	if c.in.SetWriteDeadline(end) != nil {
		return WriteNone, ErrClosed
	}
	cancelled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = c.in.SetWriteDeadline(time.Now()); close(cancelled) })
	n, err := c.in.Write(b)
	if !stop() {
		<-cancelled
	}
	_ = c.in.SetWriteDeadline(time.Time{})
	if err != nil || n != len(b) {
		c.stop(ErrClosed)
		writeErr := errors.Join(ErrClosed, err, ctx.Err())
		if n > 0 {
			if n < len(b) {
				return WritePartial, errors.Join(ErrUnknown, writeErr)
			}
			return WriteComplete, errors.Join(ErrUnknown, writeErr)
		}
		return WriteNone, writeErr
	}
	return WriteComplete, nil
}
