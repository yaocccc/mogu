package daemon

import (
	"context"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/require"
)

func TestRequestUsageBeforeStartEOF(t *testing.T) {
	t.Parallel()
	early := &driver.RequestUsage{Input: 30, Output: 10}
	final := &driver.RequestUsage{Input: 22, Output: 7}
	for _, tc := range []struct {
		name          string
		state         driver.Delivery
		early, final  *driver.RequestUsage
		ledger        string
		input, output float64
	}{
		{"terminal-replaces-early", driver.Accepted, early, final, "completed", 22, 7},
		{"terminal-only", driver.Accepted, nil, final, "completed", 22, 7},
		{"early-only", driver.Accepted, early, nil, "completed", 30, 10},
		{"no-usage", driver.Accepted, nil, nil, "completed", 0, 0},
		{"not-written", driver.NotWritten, early, final, "failed", 99, 88},
		{"rejected", driver.Rejected, early, final, "failed", 99, 88},
		{"unknown", driver.Unknown, early, final, "unknown", 99, 88},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			d := &terminalDriver{Fake: drivertest.New(drivertest.Config{Kind: "agy"}), done: make(chan driver.RequestOutcome, 1)}
			reg, err := driver.NewRegistry(driver.Instance{ID: "cx", Kind: "agy", Driver: d, Health: driver.Ready})
			require.NoError(t, err)
			h := &handle{s: &Server{backends: reg}}
			w, err := h.routes.controller.Open(ctx, reg, "cx", driver.OpenRequest{Epoch: 1, CWD: t.TempDir()})
			require.NoError(t, err)
			defer w.Close()
			h.routes.writer, h.routes.epoch = w, 1
			h.routes.history.reading = true // hold the unrelated history refresh
			op := displayAttempt(t, h, "request")
			h.beginWork()
			h.working.Input, h.working.Output = 99, 88
			h.endRouteWork()
			old := h.working
			// The permit can still hold the earlier registration time.
			op.EvidenceAfter -= 5000
			j := &routeInput{op: op, member: h.nativeRef, dispatch: dispatchAwaitReceipt}
			h.routes.sending = j
			var started time.Time
			if tc.name == "terminal-replaces-early" {
				started = time.Now().Add(-time.Second)
				h.routes.notice = &turnNotice{op: op.ID, started: started}
			}
			sub, err := w.StartRequestAdmitted(ctx, driver.Input{OperationID: op.ID,
				ConfirmSettings: func(context.Context, string) error { return nil }}, nil)
			require.NoError(t, err)
			if tc.early != nil {
				h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.StateUpdated, OperationID: op.ID,
					State: &driver.StateUpdate{}, Usage: tc.early})
				require.That(t, h.routes.earlyUsage != nil && h.working == old && j.op.State == "send_attempting")
			}

			// Make the verdict available, but run the EOF actor callback first.
			d.done <- driver.RequestOutcome{State: tc.state, Outcome: driver.TurnCompleted, Usage: tc.final}
			h.stopLiveDisplay(true)
			require.NoError(t, h.interruptRouteOperations())
			h.handleRequestStarted(j, w, sub, nil)
			row, err := h.s.index.Operation(ctx, op.ID)
			require.NoError(t, err)
			require.That(t, row.State == tc.ledger && row.Receipt == "", row)
			got := h.snapshot.Meta.Working
			require.That(t, got.Present && !got.Active && got.Turn == 0 && got.Input == tc.input && got.Output == tc.output, got)
			require.That(t, h.routes.earlyUsage == nil, "retained request usage")
			if tc.state == driver.Accepted {
				if started.IsZero() {
					started = time.UnixMilli(row.EvidenceAfter)
				}
				require.That(t, got.LineOnly && got.Started.Equal(started) && !got.Ended.Before(started), got)
			} else {
				require.That(t, h.working == old, h.working)
			}
		})
	}
}
