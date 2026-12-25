//go:build unix

package pi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/backend/questionnaire"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/mcp/askquestion"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func idleChildClient(t *testing.T, body string) *rpc.Client {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "child.sh")
	require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\n"+body+"\n"), 0700))
	c, err := rpc.Start(rpc.Config{Bin: script, NoSession: true, Cwd: dir, AgentDir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func waitUntil(t *testing.T, timeout time.Duration, msg string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(timeout); !cond(); time.Sleep(time.Millisecond) {
		require.That(t, time.Now().Before(deadline), msg)
	}
}

func TestPiDialogAnswerPreCheckCanceledKeepsPending(t *testing.T) {
	_, b, _, ctx := reservedFixture(t)
	done := make(chan error, 1)
	go func() {
		r, err := b.Send(ctx, driver.Input{OperationID: "precheck", Text: "/dialog confirm"})
		if err == nil && (r.State != driver.Accepted || r.Disposition != driver.Handled) {
			err = errors.New("not settled")
		}
		done <- err
	}()
	ev := nextEvent(t, ctx, b)
	require.That(t, ev.Kind == driver.ApprovalRequested && ev.Dialog != nil, ev)
	no := false
	a := driver.Answer{Source: ev.Source, ItemID: ev.ItemID, TurnID: ev.TurnID, ID: ev.Dialog.ID, Confirmed: &no}

	// Case 1: context already canceled before Answer.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	err := b.Answer(canceled, a)
	require.That(t, errors.Is(err, driver.ErrAnswerNotWritten) && errors.Is(err, context.Canceled), err)

	// Case 2: context canceled during b.verify, before s.Lock / s.remove.
	midCtx, midCancel := context.WithCancel(ctx)
	origVerify := b.verify
	b.verify = func(context.Context) error { midCancel(); return nil }
	err = b.Answer(midCtx, a)
	b.verify = origVerify
	require.That(t, errors.Is(err, driver.ErrAnswerNotWritten) && errors.Is(err, context.Canceled), err)

	// Dialog must remain pending (no ApprovalEnded emitted) and answerable.
	select {
	case extra := <-b.Events():
		t.Fatalf("canceled pre-check withdrew pending dialog: %+v", extra)
	default:
	}
	require.NoError(t, b.Answer(ctx, a))
	end := nextEvent(t, ctx, b)
	require.That(t, end.Kind == driver.ApprovalEnded && end.Dialog.ID == a.ID && <-done == nil, end)

	// Case 3: closed binding with canceled ctx returns ErrClosed, not ErrAnswerNotWritten.
	require.NoError(t, b.Close())
	err = b.Answer(canceled, a)
	require.That(t, errors.Is(err, driver.ErrClosed) && !errors.Is(err, driver.ErrAnswerNotWritten), err)
}

// Pause a timed answer after preflight, when it installs the native deadline.
type beforeReply struct {
	context.Context
	run func()
}

func (c beforeReply) Deadline() (time.Time, bool) {
	c.run()
	return c.Context.Deadline()
}

func TestPiDialogAbortBeforeReplyAdmission(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	// Consume the abort ACK without pumping the settlement yet.
	c, err := rpc.Start(rpc.Config{Bin: f.d.cfg.Bin, Cwd: f.cwd, AgentDir: f.d.cfg.AgentDir, NoSession: true})
	require.NoError(t, err)
	defer c.Close()
	b := newBinding(c, driver.Source{Epoch: 1}, func(context.Context) error { return nil })
	defer close(b.done)
	request := func(turn string) driver.Answer {
		ev, ok := b.track(dialogRequest(&proto.Dialog{ID: "reused", Method: "confirm", TimeoutMS: 30000}, turn), time.Now(), false)
		require.That(t, ok && ev.Dialog != nil, ev)
		return driver.Answer{Source: b.src, ID: ev.Dialog.ID, ItemID: ev.ItemID, TurnID: turn}
	}
	old := request("first")
	old.Confirmed = new(true)
	var next driver.Answer
	err = b.Answer(beforeReply{ctx, func() {
		require.NoError(t, b.Stop(ctx))
		_, ok := b.track(dialogRequest(&proto.Dialog{ID: "late", Method: "confirm"}, "first"), time.Now(), false)
		require.That(t, !ok, "admitted a buffered request from the interrupted turn")
		b.dialogs.clear() // agent_settled
		next = request("second")
	}}, old)
	next.Confirmed = new(false)
	require.NoError(t, b.Answer(ctx, next))
	require.NoError(t, b.Stop(ctx)) // ACK fences the one-way replies in the wire log
	wire, readErr := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
	require.NoError(t, readErr)
	log := string(wire)
	require.That(t, errors.Is(err, driver.ErrClosed) && strings.Count(log, "extension_ui_response") == 1 &&
		strings.Contains(log, `"confirmed": false`), err, log)
}

func TestPiDialogAnswerDoesNotHoldMutexDuringSend(t *testing.T) {
	// Child never reads stdin, so a 2 MiB write reliably blocks in the pipe buffer.
	b := newBinding(idleChildClient(t, "exec sleep 30"), driver.Source{Epoch: 1}, func(context.Context) error { return nil })
	defer close(b.done)
	ev, ok := b.track(dialogRequest(&proto.Dialog{ID: "slow-dialog", Method: "input", Title: "Prompt"}, "turn-1"), time.Now(), false)
	require.That(t, ok, "track failed")

	huge := strings.Repeat("x", 2<<20)
	ansCtx, cancelAns := context.WithCancel(t.Context())
	defer cancelAns()
	ansDone := make(chan error, 1)
	go func() {
		ansDone <- b.Answer(ansCtx, driver.Answer{Source: b.src, ID: ev.Dialog.ID, TurnID: ev.TurnID, ItemID: ev.ItemID, Value: &huge})
	}()

	waitUntil(t, 3*time.Second, "Answer held b.dialogs mutex while blocked in reply.Send", func() bool {
		b.dialogs.Lock()
		_, stillPending := b.dialogs.pending[ev.Dialog.ID]
		b.dialogs.Unlock()
		return !stillPending
	})
	select {
	case err := <-ansDone:
		t.Fatalf("expected Answer to remain blocked in stdin write, returned early: %v", err)
	default:
	}
	require.That(t, b.dialogs.TryLock(), "b.dialogs mutex unexpectedly contended during Send")
	b.dialogs.Unlock()

	other, ok := b.track(dialogRequest(&proto.Dialog{ID: "other", Method: "confirm"}, "turn-1"), time.Now(), false)
	require.That(t, ok, "second dialog not tracked")
	cancelAns()
	select {
	case err := <-ansDone:
		require.That(t, err != nil, "canceled blocked Send unexpectedly succeeded")
	case <-time.After(3 * time.Second):
		t.Fatal("Answer did not unwind after cancel")
	}
	// A failed write poisons the transport; the next dialog must not inherit
	// the first caller's cancellation as an invitation to retry.
	err := b.Answer(t.Context(), driver.Answer{Source: b.src, ID: other.Dialog.ID, TurnID: other.TurnID, ItemID: other.ItemID, Confirmed: new(false)})
	require.That(t, err != nil && !errors.Is(err, driver.ErrAnswerNotWritten), err)
}

func TestPiPumpRejectsCancelledQueuedQuestion(t *testing.T) {
	b := newBinding(idleChildClient(t, "read _ || true"), driver.Source{Epoch: 1}, func(context.Context) error { return nil })
	b.questions = make(questionnaire.Inbox, 1)

	qctx, qcancel := context.WithCancel(t.Context())
	var askErr atomic.Pointer[error]
	askDone := make(chan struct{})
	go func() {
		defer close(askDone)
		_, err := b.questions.Ask(qctx, "", []askquestion.Question{{Text: "Should not appear?"}})
		askErr.Store(&err)
	}()
	waitUntil(t, 2*time.Second, "Ask did not enqueue command", func() bool { return len(b.questions) > 0 })
	qcancel()
	<-askDone
	require.That(t, errors.Is(*askErr.Load(), context.Canceled), *askErr.Load())

	var events runEvents
	go b.pump(nil, &events)
	defer func() { close(b.done); <-b.joined }()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	require.That(t, nextEvent(t, ctx, b).Kind == driver.IdentityReady)

	waitUntil(t, 2*time.Second, "pump did not drain canceled question", func() bool { return len(b.questions) == 0 })
	select {
	case <-b.activity:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case ev := <-b.Events():
		t.Fatalf("canceled queued question emitted event: %+v", ev)
	default:
	}
}
