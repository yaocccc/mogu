// Package runtime manages Pi processes and their native
// JSONL protocol without modifying Pi's configuration.
package runtime

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/procutil"
)

type Config struct {
	Bin, Cwd, AgentDir, SessionFile string
	NoSession                       bool
	Args                            []string
	// CreateSession requires exclusive creation at the reserved absolute path.
	// It receives the open descriptor's identity before launch, instead of resuming.
	CreateSession func(selected os.FileInfo) error
	// ResumeThinking reads session-local metadata before Pi starts.
	ResumeThinking func(path string) (string, error)
	// OnExit releases writer-scoped resources even if output is still draining.
	OnExit func()
}
type Event struct {
	Data json.RawMessage
	Err  error
	// QueuedOperation identifies the sole queue update between a local
	// steer and its queued reply. Not wire data or proof of delivery.
	QueuedOperation string
	// AfterPrompt is the latest primary write eligible at agent_start
	// ingress. It excludes earlier runs, but does not prove acceptance.
	AfterPrompt string
}
type reply struct {
	data json.RawMessage
	err  error
}

type pendingCall struct {
	command string
	ch      chan reply
	steer   string
	after   uint64
}

type writeRequest struct {
	ctx     context.Context
	data    []byte
	check   func() error
	prompt  string
	result  chan error
	mu      sync.Mutex // Serializes completion with the sender's cancellation.
	writing bool
}

type writerGuard struct {
	control *os.File
	pid     int
}

type Client struct {
	cmd                  *exec.Cmd
	guard                *writerGuard
	exitGrace            time.Duration
	drainGrace           time.Duration
	birth                string // Launcher start identity; its PID alone can be recycled.
	stdin                io.WriteCloser
	stdout               io.ReadCloser
	stderr               *os.File
	sessionFile          string
	closing              atomic.Bool
	exitedBeforeClose    atomic.Bool
	closeErr             error
	reaped               bool // resource cleanup only; never evidence of a clean flush
	waitErr              error
	forcedShutdown       atomic.Bool
	writes               chan *writeRequest
	lastPrompt           atomic.Pointer[string] // local operation ID; never on the wire
	enqueued             atomic.Uint64
	queueUpdates         atomic.Uint64
	events               chan Event
	incoming             chan Event
	readPrompt           *string // stdout reader only: prompt at the first byte of this frame
	invalidBurst         bool    // stdout reader only
	queued               string  // stdout reader only
	done, stop, readDone chan struct{}
	stopWrites           chan struct{}
	writeDone            chan struct{}
	stderrDone           chan struct{}
	mu                   sync.Mutex
	pending              map[string]pendingCall
	exitErr              error
	stderrTail           []byte
	next                 atomic.Uint64
	closeOnce            sync.Once
	killOnce             sync.Once
	readOnce             sync.Once
	stopWritesOnce       sync.Once
	closeDone            chan struct{}
}

// Start selects a fixed native session and launches Pi. A non-nil client
// means the writer may have started. Even on error, it must be closed and
// the reservation retained for reconciliation.
func Start(cfg Config) (client *Client, err error) {
	cfg, err = prepareSessionConfig(cfg)
	if err != nil {
		return nil, err
	}
	if cfg.NoSession {
		return startDirect(cfg)
	}
	selected, created, err := prepareSessionFile(cfg.SessionFile, cfg.CreateSession)
	if created && selected != nil {
		defer func() {
			if client != nil {
				return
			}
			if st, e := os.Lstat(cfg.SessionFile); e == nil && os.SameFile(selected, st) && st.Size() == 0 {
				_ = os.Remove(cfg.SessionFile)
			}
		}()
	}
	if err != nil {
		return nil, err
	}
	if cfg.CreateSession == nil && cfg.ResumeThinking != nil {
		level, err := cfg.ResumeThinking(cfg.SessionFile)
		if err != nil {
			return nil, err
		}
		if level != "" {
			cfg.Args = append(slices.Clone(cfg.Args), "--thinking", level)
		}
	}
	st, err := os.Lstat(cfg.SessionFile)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(selected, st) {
		return nil, errors.New("session file changed before Pi startup")
	}
	return startDirect(cfg)
}

func startDirect(cfg Config) (*Client, error) {
	bin := cmp.Or(cfg.Bin, os.Getenv("PI_BIN"), "pi")
	resolved, err := exec.LookPath(bin)
	if err != nil {
		return nil, fmt.Errorf("pi executable %q: %w", bin, err)
	}
	args := append([]string{}, cfg.Args...)
	// The transport owns mode and session selection, not the caller's pass-through flags.
	args = append(args, "--mode", "rpc")
	if cfg.NoSession {
		args = append(args, "--no-session")
	}
	if cfg.SessionFile != "" {
		args = append(args, "--session", cfg.SessionFile)
	}
	cmd := exec.Command(resolved, args...)
	cmd.Dir = cfg.Cwd
	cmd.Env = childEnvironment(cfg.AgentDir)
	_ = procutil.SetGroup(cmd)
	// Wait may complete before stdout has drained, so keep explicit parent
	// descriptors independent of cmd.Wait. All pipes must close on startup failure.
	type pipePair struct{ r, w *os.File }
	var in, out, diagnostics pipePair
	started := false
	for _, pipe := range []*pipePair{&in, &out, &diagnostics} {
		pipe.r, pipe.w, err = os.Pipe()
		if err != nil {
			return nil, err
		}
		defer func() {
			if !started {
				pipe.r.Close()
				pipe.w.Close()
			}
		}()
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in.r, out.w, diagnostics.w
	guard, err := startPiCommand(cmd)
	if err != nil && guard == nil {
		return nil, err
	}
	started = true
	in.r.Close()
	out.w.Close()
	diagnostics.w.Close()
	c := &Client{cmd: cmd, exitGrace: writerExitGrace, drainGrace: stdoutDrainGrace, sessionFile: cfg.SessionFile, stdin: in.w, stdout: out.r, stderr: diagnostics.r, stderrDone: make(chan struct{}), writes: make(chan *writeRequest, 32), stopWrites: make(chan struct{}), events: make(chan Event), incoming: make(chan Event), done: make(chan struct{}), stop: make(chan struct{}), readDone: make(chan struct{}), writeDone: make(chan struct{}), closeDone: make(chan struct{}), pending: make(map[string]pendingCall)}
	c.guard = guard
	if guard == nil {
		c.birth = processBirth(cmd.Process.Pid) // Sampled before Wait can reap it.
	}
	go c.readLoop()
	go c.writeLoop()
	go c.eventLoop()
	go c.stderrLoop()
	onExit := cfg.OnExit
	go func() {
		err := cmd.Wait()
		if !c.closing.Load() {
			c.exitedBeforeClose.Store(true)
		}
		if onExit != nil {
			onExit()
		}
		c.mu.Lock()
		c.waitErr = err
		c.exitErr = cmp.Or(c.exitErr, err, io.EOF)
		c.mu.Unlock()
		close(c.done)
		c.stdin.Close()
		c.kill()
		// A detached descendant can keep stdout open after Wait. Give
		// already written replies time to arrive, even on a slow event stream.
		select {
		case <-c.readDone:
		case <-c.stop:
		case <-time.After(c.exitGraceTimeout()):
			c.readOnce.Do(func() {
				c.setFailure(errors.New("pi stdout did not drain after process exit"))
				close(c.readDone)
				// A caller may resume consuming a full event queue only
				// after its RPC returns. Let the reader drain the pipe tail.
				time.AfterFunc(c.drainGraceTimeout(), func() { _ = out.r.Close() })
			})
		}
	}()
	return c, err
}

// Runtime-local terminal/session markers must not make a child attach to its parent.
func childEnvironment(agentDir string) []string {
	env := []string{}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "PI_WORKBENCH_") || strings.HasPrefix(key, "PI_SURFACE_") || strings.HasPrefix(key, "CMUX_") || strings.HasPrefix(key, "HERDR_") || strings.HasPrefix(key, "KITTY_") || strings.HasPrefix(key, "WEZTERM_") {
			continue
		}
		switch key {
		case "MOGU_PLUGIN_SNAPSHOT_PARENT", "MOGU_TOKEN", "TMUX", "TMUX_PANE", "STY", "WINDOWID", "PI_SESSION_ID", "PI_SESSION_FILE":
			continue
		case "NODE_CHANNEL_FD", "NODE_CHANNEL_SERIALIZATION_MODE":
			// Parent IPC metadata (e.g. PM2) does not describe Pi's descriptors.
			continue
		case "PI_CODING_AGENT_DIR":
			if agentDir != "" {
				continue
			}
		}
		env = append(env, entry)
	}
	if agentDir != "" {
		env = append(env, "PI_CODING_AGENT_DIR="+agentDir)
	}
	return env
}
func (c *Client) PID() int {
	if c.guard != nil {
		return c.guard.pid
	}
	if c.cmd == nil || c.cmd.Process == nil {
		return 0
	}
	return c.cmd.Process.Pid
}
func (c *Client) SessionFile() string { return c.sessionFile }

// ResponseError is an explicit negative Pi acknowledgement, as opposed to an
// unknown outcome (timeout, EOF or interrupted write). No request is retried.
type ResponseError struct{ Command, Message string }

func (e *ResponseError) Error() string { return fmt.Sprintf("pi %s: %s", e.Command, e.Message) }

func (c *Client) Events() <-chan Event { return c.events }

// Err reports why the transport ended. Call it after Events closes to recover
// terminal failures that could not be queued for delivery.
func (c *Client) Err() error {
	select {
	case <-c.readDone:
	case <-c.stop:
	default:
		return nil
	}
	return c.failure()
}

func (c *Client) setFailure(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.exitErr == nil || errors.Is(c.exitErr, io.EOF) {
		c.exitErr = err
	}
}

func (c *Client) failure() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.exitErr
	if err == nil {
		err = errors.New("pi RPC closed")
	}
	if len(c.stderrTail) > 0 {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(c.stderrTail)))
	}
	return err
}

// Call returns response.data, not the outer response record. The caller owns its deadline.
func (c *Client) Call(ctx context.Context, command map[string]any) (json.RawMessage, error) {
	data, _, err := c.CallNotified(ctx, command, nil, "")
	return data, err
}

// CallNotified invokes notify synchronously once after the write attempt,
// before awaiting the correlated response. This lets a binding release
// admission without retaining a goroutine for the entire native turn.
func (c *Client) CallNotified(ctx context.Context, command map[string]any, notify func(), operation string) (json.RawMessage, string, error) {
	id := fmt.Sprintf("mogu-%d", c.next.Add(1))
	data, err := c.callWritten(ctx, id, command, notify, operation)
	return data, id, err
}

func (c *Client) callWritten(ctx context.Context, id string, command map[string]any, notify func(), operation string) (json.RawMessage, error) {
	request := make(map[string]any, len(command)+1)
	maps.Copy(request, command)
	request["id"] = id
	ch := make(chan reply, 1)
	typ, _ := command["type"].(string)
	var prompt, steer string
	if typ == "prompt" {
		if command["streamingBehavior"] == "steer" {
			steer = operation
		} else {
			prompt = operation
		}
	}
	c.mu.Lock()
	c.pending[id] = pendingCall{command: typ, ch: ch, steer: steer, after: c.queueUpdates.Load()}
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pending, id); c.mu.Unlock() }()
	err := c.send(ctx, request, nil, prompt)
	if notify != nil {
		notify()
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		select {
		case <-c.done:
		default:
			return nil, err
		}
		select {
		case <-c.readDone:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.stop:
			return nil, err
		}
	}
	return c.awaitReply(ctx, ch, err)
}

// A final response can already be queued when the command fails or the
// child exits. Only a correlated response supersedes that failure.
func (c *Client) awaitReply(ctx context.Context, ch <-chan reply, err error) (json.RawMessage, error) {
	if err == nil {
		select {
		case r := <-ch:
			return r.data, r.err
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.stop:
			return nil, c.failure()
		case <-c.readDone:
		}
	}
	select {
	case r := <-ch:
		return r.data, r.err
	default:
		if err == nil {
			err = c.failure()
		}
		return nil, err
	}
}

func (c *Client) Send(ctx context.Context, command map[string]any) error {
	return c.SendChecked(ctx, command, nil)
}

// SendChecked runs check on the sole writer immediately before the pipe write.
// A rejected command never reaches the child. The check must not perform I/O.
func (c *Client) SendChecked(ctx context.Context, command map[string]any, check func() error) error {
	return c.send(ctx, command, check, "")
}

func (c *Client) send(ctx context.Context, command map[string]any, check func() error, prompt string) error {
	select {
	case <-c.stopWrites:
		return c.failure()
	default:
	}
	if c.sessionFile != "" {
		switch command["type"] {
		case "new_session", "switch_session", "fork":
			return &ResponseError{Command: fmt.Sprint(command["type"]), Message: "open the target session in a separate writer"}
		}
	}
	data, err := json.Marshal(command)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	r := &writeRequest{ctx: ctx, data: data, check: check, prompt: prompt, result: make(chan error, 1)}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.stop:
		return c.failure()
	case <-c.done:
		return c.failure()
	case <-c.stopWrites:
		return c.failure()
	case c.writes <- r:
	}
	select {
	case err := <-r.result:
		return err
	case <-ctx.Done():
		r.mu.Lock()
		defer r.mu.Unlock()
		// A completed write wins over later cancellation. A queued request is
		// simply skipped; a started write may have left a partial JSONL record.
		select {
		case err := <-r.result:
			return err
		default:
		}
		if r.writing {
			c.failWrite(ctx.Err())
		}
		return ctx.Err()
	case <-c.stop:
		return c.failure()
	case <-c.done:
		select {
		case err := <-r.result:
			return err
		default:
			return c.failure()
		}
	case <-c.writeDone:
		select {
		case err := <-r.result:
			return err
		default:
			return c.failure()
		}
	}
}
func (c *Client) writeLoop() {
	defer close(c.writeDone)
	for {
		select {
		case <-c.done:
			return
		case <-c.stop:
			return
		case <-c.stopWrites:
			return
		case r := <-c.writes:
			r.mu.Lock()
			if err := r.ctx.Err(); err != nil {
				r.result <- err
				r.mu.Unlock()
				continue
			}
			select {
			case <-c.stop:
				r.mu.Unlock()
				return
			case <-c.stopWrites:
				r.mu.Unlock()
				return
			default:
			}
			if r.check != nil {
				if err := r.check(); err != nil {
					r.result <- err
					r.mu.Unlock()
					continue
				}
			}
			r.writing = true
			r.mu.Unlock()

			err := c.writeRecord(r)
			r.mu.Lock()
			if cancelled := r.ctx.Err(); cancelled != nil {
				err = cancelled
			}
			if err != nil {
				c.failWrite(err)
			}
			r.writing = false
			r.result <- err
			r.mu.Unlock()
		}
	}
}

// The peer can consume a complete JSONL record and start a run before
// Write returns. Keep the potentially large body ineligible while blocked,
// then publish the local boundary just before writing the closing brace
// and LF. Only the correlated reply can establish acceptance.
func (c *Client) writeRecord(r *writeRequest) error {
	write := func(data []byte) error {
		n, err := c.stdin.Write(data)
		if err == nil && n != len(data) {
			return io.ErrShortWrite
		}
		return err
	}
	if r.prompt == "" {
		return write(r.data)
	}
	// send marshals a command object. Even at EOF its prefix is invalid.
	i := len(r.data) - len("}\n")
	if err := write(r.data[:i]); err != nil {
		return err
	}
	if err := r.ctx.Err(); err != nil {
		return err
	}
	select {
	case <-c.stop:
		return c.failure()
	default:
	}
	c.lastPrompt.Store(new(r.prompt))
	return write(r.data[i:])
}

// StopWrites is called by the binding before cancelling its pump or closing the
// client. Either can cancel the active write's context, so wait for the writer
// to publish its result, never for the RPC reply. Safe to call repeatedly.
func (c *Client) StopWrites() {
	c.stopWritesOnce.Do(func() { close(c.stopWrites) })
	select {
	case <-c.writeDone:
	case <-time.After(c.exitGraceTimeout()):
		c.failWrite(context.DeadlineExceeded)
	}
}

// Once a write has started, cancellation/failure makes record framing uncertain.
// Invalidate synchronously, then kill rather than allowing graceful stdin drain
// to deliver a timed-out command. Cleanup never waits on the calling writer.
func (c *Client) failWrite(err error) {
	c.forcedShutdown.Store(true)
	c.setFailure(fmt.Errorf("pi RPC write failed: %w", err))
	c.beginClose()
	c.kill()
}

// ErrMalformedReply marks a correlated frame that cannot prove a command's outcome.
var ErrMalformedReply = errors.New("malformed pi acknowledgement")

// ReplyScalar decodes one non-null item of acknowledgement evidence. Use it
// by value so null and case aliases cannot clear or overwrite an earlier field.
type ReplyScalar[T ~string | bool] struct {
	Value T
	set   bool
}

func (f *ReplyScalar[T]) UnmarshalJSON(raw []byte) error {
	if f.set || bytes.Equal(raw, []byte("null")) {
		return ErrMalformedReply
	}
	f.set = true
	return json.Unmarshal(raw, &f.Value)
}

// Keep data opaque: it may be a whole history. Even null counts as present.
type replyData struct{ json.RawMessage }

func (d *replyData) UnmarshalJSON(raw []byte) error {
	if d.RawMessage != nil {
		return ErrMalformedReply
	}
	return d.RawMessage.UnmarshalJSON(raw)
}

// A matching ID alone is not a receipt. Only a well-formed explicit negative
// acknowledgement to this command is a ResponseError (safe native rejection).
func decodeReply(raw []byte, expected string) reply {
	var v struct {
		Type, ID, Command, Error ReplyScalar[string]
		Success                  ReplyScalar[bool]
		Data                     replyData
	}
	if json.Unmarshal(raw, &v) != nil || v.Type.Value != "response" || v.ID.Value == "" || !v.Success.set {
		return reply{err: ErrMalformedReply}
	}
	if v.Command.set && v.Command.Value != expected {
		return reply{err: ErrMalformedReply}
	}
	if !v.Success.Value {
		return reply{err: &ResponseError{Command: expected, Message: v.Error.Value}}
	}
	return reply{data: v.Data.RawMessage}
}

// PromptDisposition uses the same validation for receipts and display hints.
func PromptDisposition(raw json.RawMessage) string {
	var ack struct{ Disposition ReplyScalar[string] }
	if json.Unmarshal(raw, &ack) != nil {
		return ""
	}
	return ack.Disposition.Value
}

// Claim the one buffered reply slot before sending. Late or duplicate replies
// cannot block stdout or associate another queue update with this prompt.
func (c *Client) takePending(id, command string) (pendingCall, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	call, ok := c.pending[id]
	if !ok || command != "" && command != call.command {
		return pendingCall{}, false
	}
	delete(c.pending, id)
	return call, true
}

func (c *Client) handleFrame(raw []byte) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return
	}
	var envelope struct {
		Type, ID string
	}
	if json.Unmarshal(raw, &envelope) != nil {
		// LF already delimited the loss. Never forward the bytes or parser error.
		c.lostFrame(raw, ErrInvalidFrame)
		return
	}
	c.invalidBurst = false
	if envelope.Type == "response" && envelope.ID != "" {
		if call, ok := c.takePending(envelope.ID, ""); ok {
			r := decodeReply(raw, call.command)
			// More than one queue change makes the association ambiguous:
			// our input may already have been consumed and replaced. Stream
			// deltas do not affect it. Carry the ACK on the next event.
			if call.steer != "" && c.queueUpdates.Load() == call.after+1 && PromptDisposition(r.data) == "queued" {
				c.queued = call.steer
			}
			call.ch <- r
		}
		return
	}
	if envelope.Type == "queue_update" {
		c.queueUpdates.Add(1)
	}
	event := Event{Data: raw}
	if envelope.Type == "agent_start" && c.readPrompt != nil {
		event.AfterPrompt = *c.readPrompt
	}
	c.emit(event)
}

func (c *Client) readLoop() {
	// Publish the terminal state before eventLoop can close Events.
	defer close(c.incoming)
	defer c.readOnce.Do(func() { close(c.readDone) })
	defer c.stdout.Close()
	if err := c.readFrames(nativeFrameLimit); err != nil && !c.closing.Load() {
		c.setFailure(fmt.Errorf("read pi stdout: %w", err))
		c.forcedShutdown.Store(true)
		c.kill()
	}
	c.finishProcessRead()
	select {
	case <-c.stop:
	default:
		c.setFailure(errors.New("pi stdout closed"))
		c.emit(Event{Err: c.failure()})
	}
}

var (
	writerExitGrace  = 2 * time.Second
	stdoutDrainGrace = time.Second
)

func (c *Client) exitGraceTimeout() time.Duration {
	if c.exitGrace > 0 {
		return c.exitGrace
	}
	return writerExitGrace
}

func (c *Client) drainGraceTimeout() time.Duration {
	if c.drainGrace > 0 {
		return c.drainGrace
	}
	return stdoutDrainGrace
}

// The reader yields to an explicit Close via stop. The closer passes nil
// and owns the final exit verdict. A forced kill never certifies a clean flush.
func (c *Client) waitProcess(stop <-chan struct{}) bool {
	_ = c.stdin.Close()
	select {
	case <-c.done:
		return true
	case <-stop:
		return false
	case <-time.After(c.exitGraceTimeout()):
		if stop != nil {
			c.setFailure(errors.New("pi stdout closed before process exit"))
		}
		c.forcedShutdown.Store(true)
		c.kill()
	}
	select {
	case <-c.done:
		return true
	case <-stop:
	case <-time.After(c.drainGraceTimeout()):
	}
	return false
}

// EOF makes the RPC transport unusable, but can precede both Wait and the last
// stderr read. Finish the owned process before publishing its terminal reason,
// without dropping already accepted events or waiting forever on a broken child.
func (c *Client) finishProcessRead() {
	c.waitProcess(c.stop)
	select {
	case <-c.stderrDone:
	case <-c.stop:
		return
	case <-time.After(c.drainGraceTimeout()):
		// A descendant outside our process group may still hold stderr open.
		c.stderr.Close()
		<-c.stderrDone
	}
}

// EnqueuedEvents includes frames already received by the event loop but
// not yet delivered to its consumer. Responses bypass that queue.
func (c *Client) EnqueuedEvents() uint64 { return c.enqueued.Load() }

func (c *Client) emit(e Event) {
	e.QueuedOperation, c.queued = c.queued, ""
	select {
	case c.incoming <- e:
		c.enqueued.Add(1)
	case <-c.stop:
		// Close stops presentation, not the backend's final stdout writes.
		// Keep draining until Wait completes; closing the pipe at this point
		// could turn a clean dispose/flush into SIGPIPE and an incomplete write.
	}
}

// Buffer a bounded local burst, then apply ordinary pipe backpressure. A slow
// view must not kill Pi or discard events. One legal native frame may cross the
// soft byte limit; at most one further frame remains in readLoop.
func (c *Client) eventLoop() {
	defer close(c.events)
	in := c.incoming
	var queue eventBacklog[Event]
	for in != nil || queue.count > 0 {
		var out chan Event
		var next Event
		if queue.count > 0 {
			out = c.events
			next = queue.first()
		}
		input := in
		if queue.count >= eventQueueLimit || queue.bytes >= eventQueueBytes {
			input = nil
		}
		select {
		case <-c.stop:
			return
		case e, ok := <-input:
			if !ok {
				in = nil
			} else {
				payloadBytes := len(e.Data)
				if e.Err != nil {
					payloadBytes += len(e.Err.Error())
				}
				queue.append(e, payloadBytes)
			}
		case out <- next:
			queue.remove()
		}
	}
}
func (c *Client) stderrLoop() {
	defer close(c.stderrDone)
	defer c.stderr.Close()
	buf := make([]byte, 4096)
	for {
		n, err := c.stderr.Read(buf)
		if n > 0 {
			c.mu.Lock()
			c.stderrTail = append(c.stderrTail, buf[:n]...)
			if len(c.stderrTail) > 8192 {
				c.stderrTail = append([]byte(nil), c.stderrTail[len(c.stderrTail)-8192:]...)
			}
			c.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (c *Client) kill() {
	c.killOnce.Do(func() {
		if c.guard != nil {
			select {
			case <-c.done:
			default:
				_, _ = c.guard.control.Write([]byte{1}) // explicit force, not a lost parent
			}
			_ = c.guard.control.Close()
		} else if c.cmd != nil {
			_ = procutil.KillGroup(c.cmd)
			if c.cmd.Process != nil {
				_ = c.cmd.Process.Kill()
			}
		}
	})
}

var errLauncherExited = errors.New("Pi launcher exited before its descendants could be inspected")

// Close waits for actual process exit and descendant cleanup. Every caller
// observes the same shutdown result.
func (c *Client) Close() error {
	c.beginClose()
	<-c.closeDone
	return c.closeErr
}

// Reaped distinguishes a completed cleanup with an unsuccessful writer exit
// from a Close that could not account for the process or its descendants.
// Only a nil Close result confirms a controlled shutdown.
func (c *Client) Reaped() bool {
	select {
	case <-c.closeDone:
		return c.reaped
	default:
		return false
	}
}

func (c *Client) beginClose() {
	c.closeOnce.Do(func() {
		c.closing.Store(true)
		close(c.stop)
		go c.shutdown()
	})
}

func (c *Client) shutdown() {
	defer close(c.closeDone)
	var children map[int]string
	var cleanupErr error
	exitedEarly := false
	select {
	case <-c.done:
		exitedEarly = true // Reaped: nothing is enumerable under its old PID.
	default:
		if c.guard == nil {
			if children, cleanupErr = captureDescendants(c.PID(), c.birth); errors.Is(cleanupErr, errLauncherExited) {
				exitedEarly, cleanupErr = true, nil
			}
		}
	}
	exited := c.waitProcess(nil)
	c.kill()
	cleanupErr = errors.Join(cleanupErr, finishDescendants(children))
	_ = c.stdout.Close()
	if c.stderr != nil {
		_ = c.stderr.Close()
	}
	<-c.writeDone
	if !exited {
		cleanupErr = errors.Join(cleanupErr, errors.New("Pi did not exit after shutdown"))
	}
	if c.sessionFile != "" || c.guard != nil {
		c.mu.Lock()
		waitErr := c.waitErr
		c.mu.Unlock()
		c.reaped = cleanupErr == nil
		if waitErr != nil {
			// A nonzero writer status still follows Wait. A failed Wait, a
			// killed supervisor, or superviseWriter's failure status (125)
			// does not establish that descendant cleanup completed.
			var exit *exec.ExitError
			if !errors.As(waitErr, &exit) || c.guard != nil && (exit.ExitCode() < 0 || exit.ExitCode() == 125) {
				c.reaped = false
			}
			// A sessionless probe needs proof of cleanup, not a writer flush.
			if c.sessionFile != "" || !c.reaped {
				cleanupErr = errors.Join(cleanupErr, waitErr)
			}
		}
	}
	if c.sessionFile != "" {
		if c.forcedShutdown.Load() {
			cleanupErr = errors.Join(cleanupErr, errors.New("Pi cleanup was forced; session writes may be incomplete"))
		}
		if c.exitedBeforeClose.Load() || exitedEarly {
			cleanupErr = errors.Join(cleanupErr, errors.New("Pi launcher exited before controlled shutdown; detached writers cannot be excluded"))
		}
	}
	c.closeErr = cleanupErr
}
