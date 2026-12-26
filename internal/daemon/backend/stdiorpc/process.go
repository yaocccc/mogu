// Package stdiorpc provides shared subprocess pipe management, serialized
// deadline-bounded JSONL writes, framing, ID keys, and bounded FIFO queues
// for stdio JSON-RPC backend adapters.
package stdiorpc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/procutil"
)

const (
	DefaultMaxFrame     = 16 << 20
	DefaultWriteTimeout = 15 * time.Second
	DefaultDrainTimeout = time.Second
	DefaultCloseTimeout = 5 * time.Second
)

// WriteStatus reports how much of a JSONL frame reached the subprocess pipe.
type WriteStatus uint8

const (
	WriteNone WriteStatus = iota
	WritePartial
	WriteComplete
)

// Options configures sentinel errors, timeouts, and lifecycle hooks for a Conn.
type Options struct {
	MaxFrame     int
	WriteTimeout time.Duration
	DrainTimeout time.Duration
	CloseTimeout time.Duration

	ErrClosed   error
	ErrProtocol error
	ErrLimit    error
	ErrUnknown  error
	ErrCleanup  error

	// WrapWriteErr includes the underlying write and context errors when a pipe write fails.
	WrapWriteErr bool
	// PreferSpecificErr allows a non-ErrClosed error passed to Stop to replace an earlier ErrClosed.
	PreferSpecificErr bool
	// OnStop is invoked once when Stop transitions the connection to closed.
	OnStop func(err error)
}

func (o *Options) normalize() {
	if o.MaxFrame <= 0 {
		o.MaxFrame = DefaultMaxFrame
	}
	if o.WriteTimeout <= 0 {
		o.WriteTimeout = DefaultWriteTimeout
	}
	if o.DrainTimeout <= 0 {
		o.DrainTimeout = DefaultDrainTimeout
	}
	if o.CloseTimeout <= 0 {
		o.CloseTimeout = DefaultCloseTimeout
	}
	if o.ErrClosed == nil {
		o.ErrClosed = errors.New("stdio rpc client closed")
	}
	if o.ErrProtocol == nil {
		o.ErrProtocol = errors.New("invalid stdio rpc frame")
	}
	if o.ErrLimit == nil {
		o.ErrLimit = errors.New("stdio rpc limit exceeded")
	}
	if o.ErrUnknown == nil {
		o.ErrUnknown = errors.New("stdio rpc delivery unknown")
	}
	if o.ErrCleanup == nil {
		o.ErrCleanup = procutil.ErrCleanup
	}
}

// Conn owns one subprocess (or pipe pair), its process-group cleanup, and
// serialized deadline-bounded writes to stdin.
type Conn struct {
	cmd          *exec.Cmd
	in, out      *os.File
	done, reaped chan struct{}
	discard      chan struct{}
	gate         chan struct{}
	opts         Options

	mu          sync.Mutex
	err         error
	cleanupErr  error
	stopOnce    sync.Once
	killOnce    sync.Once
	discardOnce sync.Once
}

// Start puts cmd in its own process group, wires real os.Pipe descriptors to
// stdin/stdout, starts the process, and begins reaping its process group.
func Start(cmd *exec.Cmd, opts Options) (*Conn, error) {
	opts.normalize()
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

	c := &Conn{
		cmd:     cmd,
		in:      inW,
		out:     outR,
		done:    make(chan struct{}),
		reaped:  make(chan struct{}),
		discard: make(chan struct{}),
		gate:    make(chan struct{}, 1),
		opts:    opts,
	}
	c.gate <- struct{}{}
	go c.reap()
	return c, nil
}

// NewPipe builds a Conn backed by existing pipe descriptors (without a child process).
func NewPipe(in, out *os.File, opts Options) *Conn {
	opts.normalize()
	c := &Conn{
		in:      in,
		out:     out,
		done:    make(chan struct{}),
		discard: make(chan struct{}),
		gate:    make(chan struct{}, 1),
		opts:    opts,
	}
	c.gate <- struct{}{}
	return c
}

func (c *Conn) kill() {
	c.killOnce.Do(func() {
		if c.cmd != nil {
			c.cleanupErr = procutil.KillGroup(c.cmd)
		}
	})
}

// Stop records err, closes Done, invokes OnStop, kills the process group, and closes pipes.
func (c *Conn) Stop(err error) {
	c.stopOnce.Do(func() {
		c.mu.Lock()
		if c.err == nil || (c.opts.PreferSpecificErr && c.err == c.opts.ErrClosed && err != c.opts.ErrClosed) {
			c.err = err
		}
		finalErr := c.err
		close(c.done)
		c.mu.Unlock()
		if c.opts.OnStop != nil {
			c.opts.OnStop(finalErr)
		}
		c.kill()
		if c.in != nil {
			_ = c.in.Close()
		}
		if c.out != nil {
			_ = c.out.Close()
		}
	})
}

func (c *Conn) reap() {
	if err := procutil.ObserveExit(c.cmd.Process.Pid, c.done); err != nil {
		c.Stop(c.opts.ErrClosed)
	}
	// The unreaped leader still pins the process group ID. Reject new writes and
	// stop inherited descendants promptly, while letting the reader drain buffered
	// tail replies and notifications before done closes.
	c.mu.Lock()
	if c.err == nil {
		c.err = c.opts.ErrClosed
	}
	c.mu.Unlock()
	_ = c.in.Close()
	c.kill()
	select {
	case <-c.done:
	case <-time.After(c.opts.DrainTimeout):
		c.Stop(c.opts.ErrClosed)
	}
	_ = c.cmd.Wait()
	close(c.reaped)
}

// CloseDiscard closes the discard channel without stopping the process.
func (c *Conn) CloseDiscard() {
	c.discardOnce.Do(func() { close(c.discard) })
}

// Close terminates the process group, discards queued events, and waits for reap.
func (c *Conn) Close() error {
	c.CloseDiscard()
	c.Stop(c.opts.ErrClosed)
	if c.reaped == nil {
		return c.cleanupErr
	}
	select {
	case <-c.reaped:
		return c.cleanupErr
	case <-time.After(c.opts.CloseTimeout):
		return errors.Join(c.cleanupErr, c.opts.ErrCleanup)
	}
}

func (c *Conn) Out() io.Reader           { return c.out }
func (c *Conn) Done() <-chan struct{}    { return c.done }
func (c *Conn) Discard() <-chan struct{} { return c.discard }
func (c *Conn) Reaped() <-chan struct{}  { return c.reaped }
func (c *Conn) Err() error               { c.mu.Lock(); defer c.mu.Unlock(); return c.err }
func (c *Conn) PID() int {
	if c.cmd == nil || c.cmd.Process == nil {
		return 0
	}
	return c.cmd.Process.Pid
}

// AcquireGate and ReleaseGate let tests pause serialized writes deterministically.
func (c *Conn) AcquireGate() { <-c.gate }
func (c *Conn) ReleaseGate() { c.gate <- struct{}{} }

// WriteChecked marshals msg as one JSONL frame, runs check under the write gate,
// and writes the frame with a bounded write deadline.
func (c *Conn) WriteChecked(ctx context.Context, msg any, check func() error) (WriteStatus, error) {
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
		return WriteNone, c.opts.ErrProtocol
	}
	if len(b) >= c.opts.MaxFrame {
		return WriteNone, c.opts.ErrLimit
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
	end := time.Now().Add(c.opts.WriteTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(end) {
		end = d
	}
	if c.in.SetWriteDeadline(end) != nil {
		return WriteNone, c.opts.ErrClosed
	}
	cancelled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = c.in.SetWriteDeadline(time.Now()); close(cancelled) })
	n, err := c.in.Write(b)
	if !stop() {
		<-cancelled
	}
	_ = c.in.SetWriteDeadline(time.Time{})
	if err != nil || n != len(b) {
		c.Stop(c.opts.ErrClosed)
		writeErr := c.opts.ErrClosed
		if c.opts.WrapWriteErr {
			writeErr = errors.Join(c.opts.ErrClosed, err, ctx.Err())
		}
		if n > 0 {
			if n < len(b) {
				return WritePartial, errors.Join(c.opts.ErrUnknown, writeErr)
			}
			return WriteComplete, errors.Join(c.opts.ErrUnknown, writeErr)
		}
		return WriteNone, writeErr
	}
	return WriteComplete, nil
}
