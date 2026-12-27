package daemon

import (
	"context"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/require"
)

func TestRequestOverlapFailedSteer(t *testing.T) {
	for _, mode := range []string{"not-written", "unknown", "preflight", "prompt-still-running", "eof", "eof-debt"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			d := &terminalDriver{Fake: drivertest.New(drivertest.Config{Kind: "agy"}), done: make(chan driver.RequestOutcome, 1)}
			reg, err := driver.NewRegistry(driver.Instance{ID: "cx", Kind: "agy", Driver: d, Health: driver.Ready, Capabilities: driver.Capabilities{Steer: true}})
			require.NoError(t, err)
			h := &handle{s: &Server{backends: reg}}
			w, err := h.routes.controller.Open(ctx, reg, "cx", driver.OpenRequest{Epoch: 1, CWD: t.TempDir()})
			require.NoError(t, err)
			defer w.Close()
			h.routes.writer, h.routes.epoch = w, 1
			h.routes.history.reading = true
			op := displayAttempt(t, h, "prompt")
			first := &routeInput{op: op, member: h.nativeRef, dispatch: dispatchAwaitRequest}
			sub, err := w.StartRequestAdmitted(ctx, driver.Input{OperationID: op.ID, Intent: "next",
				ConfirmSettings: func(context.Context, string) error { return nil }}, nil)
			require.NoError(t, err)
			h.routes.requests = []*routeInput{first}
			h.beginRequestDisplay(first)
			started := h.working.Started

			op2, _, err := h.s.index.RegisterOperation(ctx, catalog.Operation{ID: "steer", LogicalID: op.LogicalID, Route: op.Route, Intent: "steer"}, []byte("steer"))
			require.NoError(t, err)
			second := &routeInput{op: op2, member: h.nativeRef, dispatch: dispatchPreparing}
			h.routes.sending = second
			if mode != "preflight" {
				require.NoError(t, h.advance(second, "send_attempting", "", ""))
				second.dispatch = dispatchAwaitReceipt
			}
			// Vary which callback reaches the actor first, without timers.
			out := driver.RequestOutcome{State: driver.Accepted, Outcome: driver.TurnCompleted, Usage: &driver.RequestUsage{Input: 22, Output: 7}}
			if mode != "prompt-still-running" {
				d.done <- out
				out = <-sub.Done
				if mode != "eof" && mode != "eof-debt" {
					h.finishRequest(first, w, out)
				}
			}
			want := "failed"
			switch mode {
			case "eof-debt":
				// EOF sees the first verdict while the second write still has
				// no verdict. A failed terminal write must not strand its reply.
				InstallReviewFault(h.s, op.ID, "completed")
				var replies int
				second.reply = func(_ any, err error) {
					require.NoError(t, err)
					replies++
				}
				require.That(t, h.interruptRouteOperations() == catalog.ErrUnresolved)
				require.That(t, replies == 1 && second.op.State == "unknown" && !second.op.NotDelivered, replies, second.op)
				h.retryTerminal()
				saved, err := h.s.index.Operation(ctx, op.ID)
				require.That(t, err == nil && saved.State == "completed" && replies == 1 && !h.routes.hasDebt() && !h.routes.inFlight(), saved, err)
				return
			case "preflight":
				h.routeNotWritten(second, "preparation_failed")
			case "unknown":
				want = "unknown"
				h.handleRequestStarted(second, w, driver.RequestSubmission{State: driver.RequestUnknown}, driver.ErrDeliveryUnknown)
			default:
				sub2, err := w.StartRequestAdmitted(ctx, driver.Input{OperationID: op2.ID, Intent: "steer",
					ConfirmSettings: func(context.Context, string) error { return driver.ErrPreparation }}, nil)
				require.That(t, sub2.State == driver.RequestNotWritten && err == driver.ErrPreparation, sub2, err)
				if mode == "eof" {
					require.NoError(t, h.interruptRouteOperations())
					h.finishRequest(first, w, out) // late callback
				}
				h.handleRequestStarted(second, w, sub2, err)
				if mode == "prompt-still-running" {
					require.That(t, h.working.Active && h.routes.runningInput() == op.ID, h.working)
					d.done <- out
					h.finishRequest(first, w, <-sub.Done)
				}
			}
			require.That(t, first.op.State == "completed" && second.op.State == want, first.op, second.op)
			for _, id := range []string{op.ID, op2.ID} {
				_, retained := w.RequestOutcome(id)
				require.That(t, !retained, "retained consumed verdict", id)
			}
			got := h.snapshot.Meta.Working
			require.That(t, !h.routes.inFlight() && !got.Active && got.Started.Equal(started) && !got.Ended.Before(started), got)
			require.That(t, got.Input == 22 && got.Output == 7, got)
		})
	}
}
