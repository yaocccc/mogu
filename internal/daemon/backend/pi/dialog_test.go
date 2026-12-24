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
	b.verify = func(vctx context.Context) error {
		midCancel()
		return nil
	}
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

	// Case 3: closed binding with canceled ctx must return ErrClosed, not ErrAnswerNotWritten.
	require.NoError(t, b.Close())
	err = b.Answer(canceled, a)
	require.That(t, errors.Is(err, driver.ErrClosed) && !errors.Is(err, driver.ErrAnswerNotWritten), err)
}

func TestPiDialogAnswerDoesNotHoldMutexDuringSend(t *testing.T) {
	// Child never reads stdin, so a 2 MiB write reliably blocks in the pipe buffer.
	c := idleChildClient(t, "exec sleep 30")

	b := newBinding(c, driver.Source{Epoch: 1}, func(context.Context) error { return nil })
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

	// Wait until Answer removes the dialog and unlocks b.dialogs before Send.
	deadline := time.Now().Add(3 * time.Second)
	for {
		b.dialogs.Lock()
		_, stillPending := b.dialogs.pending[ev.Dialog.ID]
		b.dialogs.Unlock()
		if !stillPending {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Answer held b.dialogs mutex while blocked in reply.Send")
		}
		time.Sleep(time.Millisecond)
	}
	// Answer must still be blocked inside reply.Send while we freely lock b.dialogs.
	select {
	case err := <-ansDone:
		t.Fatalf("expected Answer to remain blocked in stdin write, returned early: %v", err)
	default:
	}
	require.That(t, b.dialogs.TryLock(), "b.dialogs mutex unexpectedly contended during Send")
	b.dialogs.Unlock()

	cancelAns()
	select {
	case err := <-ansDone:
		require.That(t, err != nil, "canceled blocked Send unexpectedly succeeded")
	case <-time.After(3 * time.Second):
		t.Fatal("Answer did not unwind after cancel")
	}
}

func TestPiPumpRejectsCancelledQueuedQuestion(t *testing.T) {
	c := idleChildClient(t, "read _ || true")

	b := newBinding(c, driver.Source{Epoch: 1}, func(context.Context) error { return nil })
	b.questions = make(questionnaire.Inbox, 1)

	qctx, qcancel := context.WithCancel(t.Context())
	var askErr atomic.Pointer[error]
	askDone := make(chan struct{})
	go func() {
		defer close(askDone)
		_, err := b.questions.Ask(qctx, "", []askquestion.Question{{Text: "Should not appear?"}})
		askErr.Store(&err)
	}()
	// Wait until Ask has placed its Command in the buffered inbox, then cancel before pump starts.
	deadline := time.Now().Add(2 * time.Second)
	for len(b.questions) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("Ask did not enqueue command")
		}
		time.Sleep(time.Millisecond)
	}
	qcancel()
	<-askDone
	require.That(t, errors.Is(*askErr.Load(), context.Canceled), *askErr.Load())

	var events runEvents
	go b.pump(nil, &events)
	defer func() {
		close(b.done)
		<-b.joined
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	require.That(t, nextEvent(t, ctx, b).Kind == driver.IdentityReady)

	// Wait for the pump to pull and reject the canceled command from inbox, then confirm no dialog emitted.
	for len(b.questions) > 0 {
		if ctx.Err() != nil {
			t.Fatal("pump did not drain canceled question")
		}
		time.Sleep(time.Millisecond)
	}
	// Synchronize with the pump by taking one activity sample after draining inbox.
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
