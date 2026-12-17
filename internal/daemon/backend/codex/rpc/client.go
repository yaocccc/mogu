// Package rpc owns one Codex App Server subprocess and its two-way JSONL stream.
// It does not decide thread ownership, native acceptance, permissions or retries.
package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	maxFrame   = 16 << 20
	maxPending = 64
	// Absorb bursts of small notifications without increasing the byte budget.
	maxEvents     = 4096
	maxEventBytes = 32 << 20
)

var (
	ErrClosed   = errors.New("codex app-server disconnected")
	ErrProtocol = errors.New("invalid codex app-server frame")
	ErrLimit    = errors.New("codex app-server limit exceeded")
	ErrStale    = errors.New("codex server request is no longer pending")
	ErrUnknown  = errors.New("codex request delivery or result unknown")
)

// RemoteError contains no backend-controlled text, paths or stdout/stderr.
type RemoteError struct {
	Code int64
	// Only a diagnostic hint for thread/delete, never ownership evidence.
	ThreadReferenced bool
	// Exact thread/read diagnostic for the requested ID, not proof of absence.
	ThreadNotLoaded bool
}

func (e *RemoteError) Error() string { return fmt.Sprintf("codex app-server error %d", e.Code) }

type Config struct {
	Bin, Dir, Home  string   // trusted executable, absolute working directory and CODEX_HOME
	Env             []string // nil: inherit the daemon's native environment; Home always wins
	ExperimentalAPI bool     // opt in per connection; never required by ordinary writers
}

type Client struct {
	cmd                *exec.Cmd
	in, out            *os.File
	done, reaped       chan struct{}
	discard            chan struct{}
	events             chan Event
	incoming           chan Event
	gate               chan struct{}
	mu                 sync.Mutex
	next               int64
	received           uint64 // notifications/requests framed before a correlated reply
	pending            map[int64]*pendingCall
	requests           map[string]*Request
	seen               map[string]struct{}
	err, cleanupErr    error
	stopOnce, killOnce sync.Once
	discardOnce        sync.Once
}
type pendingCall struct {
	reply        chan response
	threadReadID string
	writing      bool // guarded by Client.mu; reject replies to an ID still queued for the pipe
}
type response struct {
	result   json.RawMessage
	err      *RemoteError
	received uint64
}

// Start checks initialize.codexHome against the configured home. The
// startup context is not the lifetime of the returned connection; Close is.
func Start(ctx context.Context, cfg Config) (*Client, error) {
	if cfg.Bin == "" || (!filepath.IsAbs(cfg.Bin) && filepath.Base(cfg.Bin) != cfg.Bin) || !filepath.IsAbs(cfg.Dir) || !filepath.IsAbs(cfg.Home) {
		return nil, errors.New("invalid codex app-server configuration")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd := exec.Command(cfg.Bin, "app-server")
	if err := configure(cmd); err != nil {
		return nil, err
	}
	cmd.Dir = cfg.Dir
	env := cfg.Env
	if env == nil {
		env = cmd.Environ()
	}
	for _, v := range env {
		if !strings.HasPrefix(v, "CODEX_HOME=") && !strings.HasPrefix(v, "PI_") && !strings.HasPrefix(v, "MOGU_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, "CODEX_HOME="+cfg.Home)
	// Use real descriptors: no exec-owned copier goroutine to hang on a descendant.
	r, w, err := os.Pipe()
	if err != nil {
		return nil, errors.New("cannot create codex pipes")
	}
	defer r.Close()
	out, ow, err := os.Pipe()
	if err != nil {
		w.Close()
		return nil, errors.New("cannot create codex pipes")
	}
	defer ow.Close()
	cmd.Stdin = r
	cmd.Stdout = ow // nil Stderr sends native diagnostics directly to the null device.
	if err = cmd.Start(); err != nil {
		out.Close()
		w.Close()
		return nil, errors.New("cannot start codex app-server")
	}
	_ = r.Close()
	_ = ow.Close()
	c := &Client{
		cmd: cmd, in: w, out: out,
		done: make(chan struct{}), reaped: make(chan struct{}), gate: make(chan struct{}, 1),
		events: make(chan Event), incoming: make(chan Event), discard: make(chan struct{}), pending: make(map[int64]*pendingCall),
		requests: make(map[string]*Request), seen: make(map[string]struct{}),
	}
	c.gate <- struct{}{}
	go c.pump()
	go c.read()
	go c.reap()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var init struct{ UserAgent, CodexHome string }
	params := map[string]any{"clientInfo": map[string]string{"name": "mogu", "version": "1"}}
	if cfg.ExperimentalAPI {
		params["capabilities"] = map[string]bool{"experimentalApi": true}
	}
	_, err = c.Call(ctx, "initialize", params, &init)
	if err == nil && (init.UserAgent == "" || filepath.Clean(cfg.Home) != filepath.Clean(init.CodexHome)) {
		err = ErrProtocol
	}
	if err == nil {
		_, err = c.writeFrame(ctx, map[string]any{"method": "initialized"})
	}
	if err != nil {
		if cerr := c.Close(); cerr != nil {
			return c, errors.Join(err, cerr)
		}
		return nil, err
	}
	return c, nil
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
	})
}
func (c *Client) reap() {
	observeExit(c)
	// The unreaped leader still pins the group ID. Stop inherited writers
	// promptly but let read deliver the final responses before closing done.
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
		// A detached helper can keep the other end open indefinitely.
		c.stop(ErrClosed)
	}
	_ = c.cmd.Wait()
	close(c.reaped)
}
func (c *Client) Close() error {
	c.discardOnce.Do(func() { close(c.discard) })
	c.stop(ErrClosed)
	select {
	case <-c.reaped:
		return c.cleanupErr
	case <-time.After(5 * time.Second):
		return errors.New("codex process group cleanup uncertain")
	}
}
func (c *Client) Done() <-chan struct{} { return c.done }
func (c *Client) Err() error            { c.mu.Lock(); defer c.mu.Unlock(); return c.err }
func (c *Client) Events() <-chan Event  { return c.events }

// Received is a fence for events framed before a correlated metadata reply.
func (c *Client) Received() uint64 { c.mu.Lock(); defer c.mu.Unlock(); return c.received }

// Drained checks a consumer's processed count against ingress, not the
// length of its channel. A queued or still unresolved request prevents idle.
func (c *Client) Drained(processed uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err == nil && c.received == processed && len(c.requests) == 0
}

// Call returns written=true only for a complete frame written to stdin. This
// is not acceptance. An ambiguous result (including a partial frame) matches
// ErrUnknown. A correlated error is *RemoteError; business semantics are native.
func (c *Client) Call(ctx context.Context, method string, params, result any) (written bool, err error) {
	return c.CallWritten(ctx, method, params, result, nil)
}

// CallWritten closes barrier after the write attempt and before waiting for an
// answer. A barrier also closes on pre-write failure. Never reuse a barrier.
func (c *Client) CallWritten(ctx context.Context, method string, params, result any, barrier chan<- struct{}) (written bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return c.callWritten(ctx, method, params, result, barrier, nil)
}

// CallTurnWritten uses the adapter's bounded receipt deadline.
// The returned event count stops at the correlated reply. Later notifications
// must not delay a receipt while the adapter reconciles earlier turns.
func (c *Client) CallTurnWritten(ctx context.Context, method string, params, result any, barrier chan<- struct{}) (bool, uint64, error) {
	if _, bounded := ctx.Deadline(); !bounded || method != "turn/start" && method != "turn/steer" && method != "thread/compact/start" {
		if barrier != nil {
			close(barrier)
		}
		return false, 0, ErrProtocol
	}
	var before uint64
	w, err := c.callWritten(ctx, method, params, result, barrier, &before)
	return w, before, err
}

func (c *Client) callWritten(ctx context.Context, method string, params, result any, barrier chan<- struct{}, before *uint64) (written bool, err error) {
	signal := func() {
		if barrier != nil {
			close(barrier)
			barrier = nil
		}
	}
	defer signal()
	c.mu.Lock()
	if c.err != nil {
		err = c.err
		c.mu.Unlock()
		return false, err
	}
	if len(c.pending) >= maxPending {
		c.mu.Unlock()
		return false, ErrLimit
	}
	c.next++
	id := c.next
	ch := make(chan response, 1)
	call := &pendingCall{reply: ch}
	if method == "thread/read" {
		p, _ := params.(map[string]any)
		call.threadReadID, _ = p["threadId"].(string)
	}
	c.pending[id] = call
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pending, id); c.mu.Unlock() }()
	if params == nil {
		params = struct{}{}
	}
	written, err = c.writeChecked(ctx, map[string]any{"id": id, "method": method, "params": params}, func() error {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.err != nil {
			return c.err
		}
		call.writing = true
		return nil
	})
	signal()
	if err != nil {
		return written, err
	}
	var res response
	select {
	case res = <-ch:
	case <-ctx.Done():
		err = ctx.Err()
	case <-c.done:
		err = c.Err()
	}
	if err != nil {
		select {
		case res = <-ch:
		default:
			return true, errors.Join(ErrUnknown, err)
		}
	}
	if before != nil {
		*before = res.received
	}
	if res.err != nil {
		return true, res.err
	}
	// object decoded the result into an owned RawMessage. Only its
	// correlated caller receives it, so no second copy is needed.
	if raw, ok := result.(*json.RawMessage); ok && raw != nil {
		*raw = res.result
		return true, nil
	}
	if result != nil && json.Unmarshal(res.result, result) != nil {
		return true, errors.Join(ErrUnknown, ErrProtocol)
	}
	return true, nil
}

func (c *Client) writeFrame(ctx context.Context, msg any) (bool, error) {
	return c.writeChecked(ctx, msg, nil)
}
func (c *Client) writeChecked(ctx context.Context, msg any, check func() error) (bool, error) {
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-c.done:
		return false, c.Err()
	case <-c.gate:
	}
	defer func() { c.gate <- struct{}{} }()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := c.Err(); err != nil {
		return false, err
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return false, ErrProtocol
	}
	if len(b) >= maxFrame {
		return false, ErrLimit
	}
	b = append(b, '\n')
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if check != nil {
		if err := check(); err != nil {
			return false, err
		}
	}
	end := time.Now().Add(15 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(end) {
		end = d
	}
	if c.in.SetWriteDeadline(end) != nil {
		return false, ErrClosed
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
		if n > 0 {
			return n == len(b), errors.Join(ErrUnknown, ErrClosed)
		}
		return false, ErrClosed
	}
	return true, nil
}
