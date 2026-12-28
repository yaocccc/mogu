//go:build linux

package daemon

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// Completion and the event stream reach the actor through separate jobs.
type requestFenceDriver struct {
	*streamBenchDriver
	done map[string]chan driver.RequestOutcome
}

func (d *requestFenceDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := d.streamBenchDriver.Open(ctx, req)
	if err != nil {
		return b, err
	}
	return struct {
		driver.Binding
		driver.RequestRunner
	}{b, d}, nil
}

func (d *requestFenceDriver) StartRequest(_ context.Context, in driver.Input, written chan<- struct{}) (driver.RequestSubmission, error) {
	close(written)
	return driver.RequestSubmission{State: driver.RequestPending, Done: d.done[in.OperationID]}, nil
}

func TestRequestOutcomeEventFence(t *testing.T) {
	for _, order := range []string{"event-first", "result-first", "metadata-last", "force-close"} {
		t.Run(order, func(t *testing.T) {
			d := &requestFenceDriver{
				streamBenchDriver: &streamBenchDriver{Fake: drivertest.New(drivertest.Config{Kind: "pi"})},
				done:              make(map[string]chan driver.RequestOutcome),
			}
			h := newCatalogActor(t, d).h
			h.file = ""
			h.routes.history.reading = true // no async refresh can supply the missing row
			w, ctx := h.routes.writer, t.Context()
			start := func(id, intent string) {
				t.Helper()
				op, _, err := h.s.index.RegisterOperation(ctx, catalog.Operation{
					ID: id, LogicalID: h.logicalID, Intent: intent, Route: "route",
				}, []byte(id))
				require.NoError(t, err)
				op, err = h.s.index.AdvanceOperation(ctx, id, "registered", "send_attempting", "", "")
				require.NoError(t, err)
				j := &routeInput{op: op, member: h.nativeRef, dispatch: dispatchAwaitReceipt}
				h.routes.sending = j
				d.done[id] = make(chan driver.RequestOutcome, 1)
				sub, err := w.StartRequestAdmitted(ctx, driver.Input{OperationID: id, Intent: intent, Text: id}, nil)
				require.NoError(t, err)
				h.handleRequestStarted(j, w, sub, nil)
			}
			message := func(id string, items ...view.Item) func() {
				t.Helper()
				require.NoError(t, d.Emit(d.binding, driver.Event{Kind: driver.MessageUpdated, OperationID: id,
					Live: &driver.LiveFrame{Items: items, MessageCount: len(items)}}))
				return nextCodexPost(t, h)
			}
			start("a", "next")
			tool := view.Item{ID: "tool", Role: "tool", ToolName: "run", ToolID: "X", Running: true}
			message("a", view.Item{ID: "a", Role: "user", Text: "first"}, tool)() // seq 2
			start("b", "steer")
			d.done["a"] <- driver.RequestOutcome{State: driver.Accepted, Outcome: driver.TurnCompleted, AfterEventSeq: 2}
			nextCodexPost(t, h)()
			tool.Running, tool.HasResult, tool.Text = false, true, "ran"
			user := view.Item{ID: "b", Role: "user", Text: "second"}
			message("b", user, tool)() // seq 3
			require.That(t, h.snapshot.Meta.Busy && len(h.snapshot.Items) == 3 && h.snapshot.Items[1].HasResult, h.snapshot.Items)

			held := message("b", user, tool, view.Item{ID: "end", Role: "assistant", Text: "final"})
			through := uint64(4)
			if order == "metadata-last" {
				require.NoError(t, d.Emit(d.binding, driver.Event{Kind: driver.NameUpdated, Text: "renamed", FallbackName: true}))
				through++
			}
			if order == "event-first" {
				held()
			}
			var metadata func()
			if order == "metadata-last" {
				metadata = nextCodexPost(t, h)
			}
			d.done["b"] <- driver.RequestOutcome{State: driver.Accepted, Outcome: driver.TurnCompleted, AfterEventSeq: through}
			nextCodexPost(t, h)()
			if order != "event-first" {
				_, retained := w.RequestOutcome("b")
				require.That(t, h.snapshot.Meta.Busy && retained && len(h.snapshot.Items) == 3, "idle before display", h.snapshot.Meta.Busy, retained, len(h.snapshot.Items))
				if order == "force-close" {
					require.NoError(t, h.interruptRouteOperations())
					h.routes.epoch++ // the held event cannot update a replacement
				}
				held()
				if metadata != nil {
					require.That(t, h.snapshot.Meta.Busy, "settled before metadata")
					metadata()
				}
			}
			_, retained := w.RequestOutcome("b")
			require.That(t, !h.snapshot.Meta.Busy && !retained && !h.routes.inFlight())
			for _, id := range []string{"a", "b"} {
				saved, err := h.s.index.Operation(ctx, id)
				require.That(t, err == nil && saved.State == "completed" && !saved.NotDelivered, saved, err)
			}
			items := h.snapshot.Items
			if order == "force-close" {
				require.That(t, len(items) == 3, "applied stale event")
				return
			}
			require.That(t, len(items) == 4 && items[0].Text == "first" && items[1].Text == "ran" &&
				items[2].Text == "second" && items[3].Text == "final", items)
		})
	}
}

// Stop forwarding at the binding boundary, not at the native state RPC.
// The real pump can finish an entire run before either idle sample.
type heldTurnDriver struct {
	driver.Driver
	driver.ExecutionPolicyProvider
	binding *heldTurnBinding
}

type heldTurnBinding struct {
	driver.Binding
	driver.IdleChecker
	driver.TurnWatermarker
	forward chan driver.Event
}

func (b *heldTurnBinding) Events() <-chan driver.Event { return b.forward }

func (d *heldTurnDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := d.Driver.Open(ctx, req)
	if err != nil {
		return b, err
	}
	d.binding = &heldTurnBinding{b, b.(driver.IdleChecker), b.(driver.TurnWatermarker), make(chan driver.Event, 1)}
	d.binding.forward <- <-b.Events() // IdentityReady only
	return d.binding, nil
}

func TestPiBufferedRunBeforeIdle(t *testing.T) {
	root := t.TempDir()
	t.Setenv("MOGU_TEST_DIR", root)
	bin, err := filepath.Abs("../../tests/fake_rpc.py")
	require.NoError(t, err)
	native, err := newNativePi(filepath.Join(root, "agent"), bin)
	require.NoError(t, err)
	d := &heldTurnDriver{Driver: native, ExecutionPolicyProvider: native}
	h := newCatalogActor(t, d).h
	h.file = ""
	r := &h.routes
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	op, _, err := h.s.index.RegisterOperation(ctx, catalog.Operation{ID: "original", LogicalID: h.logicalID, Intent: "next", Route: "route"}, []byte("once"))
	require.NoError(t, err)
	op, err = h.s.index.AdvanceOperation(ctx, op.ID, "registered", "send_attempting", "", "")
	require.NoError(t, err)
	// The first run ended before its receipt. Drive a competing run using
	// the fixture's synchronous prompt (both lifecycle edges precede ACK).
	r.earlyEnd = map[string]driver.TurnOutcome{"": driver.TurnFailed}
	receipt, err := r.writer.Send(ctx, driver.Input{OperationID: "other", Text: "other"})
	require.That(t, err == nil && receipt.State == driver.Accepted, receipt, err)
	idle, err := r.writer.ConfirmIdle(ctx)
	require.That(t, err == nil && idle, "native pump not idle", err)
	op, err = h.s.index.AdvanceOperation(ctx, op.ID, "send_attempting", "accepted", "", "")
	require.NoError(t, err)
	require.That(t, h.trackAccepted(op, ""))
	nextCodexPost(t, h)() // idle result, with no competing actor activity yet
	saved, err := h.s.index.Operation(ctx, op.ID)
	require.NoError(t, err)
	require.That(t, saved == op && r.settle != nil && !r.settle.inFlight && r.settle.retry != nil, "idle overtook buffered run", saved)

	for ended := false; !ended; {
		select {
		case ev, ok := <-d.binding.Binding.Events():
			require.That(t, ok, "binding exited before competing end")
			d.binding.forward <- ev
			nextCodexPost(t, h)()
			ended = ev.Kind == driver.TurnEnded
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	select {
	case <-r.settle.retryChan():
		h.probeRouteSettlement()
	case <-ctx.Done():
		t.Fatal("no settlement retry")
	}
	nextCodexPost(t, h)()
	saved, err = h.s.index.Operation(ctx, op.ID)
	require.NoError(t, err)
	require.That(t, r.settle == nil && len(r.turns) == 0 && saved.State == "accepted" && saved.Reason == "terminal_unknown" && !saved.NotDelivered, saved)
}
