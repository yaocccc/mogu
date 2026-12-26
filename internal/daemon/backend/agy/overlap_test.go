//go:build unix

package agy_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestOverlappingPrompts(t *testing.T) {
	for _, mode := range []string{"finish", "stop", "reject-pre", "perm:run_command", "elicit:single-select"} {
		t.Run(mode, func(t *testing.T) {
			trace := filepath.Join(t.TempDir(), "trace")
			t.Setenv("FAKE_AGY_TRACE_FILE", trace)
			d, _, cwd := newTestDriver(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
			require.NoError(t, err)
			defer b.Close()
			rr := b.(driver.RequestRunner)
			stop := b.(driver.TargetedStopper)
			start := func(op, intent, text string) driver.RequestSubmission {
				t.Helper()
				written := make(chan struct{})
				sub, err := rr.StartRequest(ctx, driver.Input{OperationID: op, Intent: intent, Text: text}, written)
				require.NoError(t, err)
				require.That(t, sub.State == driver.RequestPending && sub.Done != nil, sub)
				select {
				case <-written:
				default:
					t.Fatal("write not signalled")
				}
				return sub
			}
			verdict := func(sub driver.RequestSubmission) driver.RequestOutcome {
				t.Helper()
				select {
				case out, ok := <-sub.Done:
					require.That(t, ok, "missing verdict")
					return out
				case <-ctx.Done():
					t.Fatal("missing verdict")
					return driver.RequestOutcome{}
				}
			}
			first := start("first", "next", "overlap:start")
			ev := waitForEvent(t, b, 3*time.Second, func(e driver.Event) bool { return e.Kind == driver.MessageUpdated })
			require.That(t, ev.OperationID == "first", ev)
			gate := filepath.Join(t.TempDir(), "gate")
			text := mode
			if mode == "finish" || mode == "stop" {
				text = "usage-hold:" + gate
			}
			second := start("second", "steer", text)
			require.That(t, agy.Capabilities().Steer, "missing capability")
			wantCancels := 0
			if mode == "reject-pre" {
				out := verdict(second)
				require.That(t, out.State == driver.Rejected && out.Usage == nil, out)
				require.NoError(t, stop.StopOperation(ctx, "first", ""))
				wantCancels = 1
				out = verdict(first)
				require.That(t, out.State == driver.Accepted && out.Outcome == driver.TurnInterrupted, out)
			} else {
				out := verdict(first)
				require.That(t, out.State == driver.Accepted && out.Outcome == driver.TurnCompleted, out)
				require.That(t, out.Usage != nil && *out.Usage == (driver.RequestUsage{Input: 7, Output: 2}), out.Usage)
				idle, err := b.(driver.IdleChecker).ConfirmIdle(ctx)
				require.That(t, err == nil && !idle, idle, err)
				require.That(t, errors.Is(stop.StopOperation(ctx, "first", ""), driver.ErrBusy), "stale stop")
				select {
				case out := <-second.Done:
					t.Fatalf("second RPC settled early: %+v", out)
				default:
				}
				want := driver.TurnCompleted
				if mode == "finish" || mode == "stop" {
					ev = waitForEvent(t, b, 3*time.Second, func(e driver.Event) bool { return e.Kind == driver.MessageUpdated })
					require.That(t, ev.OperationID == "second" && ev.Live.Items[0].Text == text && ev.Live.Items[1].Text == "waiting...", ev)
					if mode == "stop" {
						require.NoError(t, stop.StopOperation(ctx, "second", ""))
						want = driver.TurnInterrupted
						wantCancels = 1
					} else {
						require.NoError(t, os.WriteFile(gate, nil, 0600))
					}
				} else {
					ev = waitForEvent(t, b, 3*time.Second, func(e driver.Event) bool { return e.Kind == driver.ApprovalRequested })
					require.That(t, ev.OperationID == "second", ev)
					sub, err := rr.StartRequest(ctx, driver.Input{OperationID: "third", Intent: "steer", Text: "blocked"}, nil)
					require.That(t, errors.Is(err, driver.ErrBusy) && sub.State == driver.RequestNotWritten, sub, err)
					require.NoError(t, b.(driver.Responder).Answer(ctx, driver.Answer{Source: b.Source(), OperationID: "second", ID: ev.Dialog.ID, ItemID: ev.ItemID, Cancelled: true}))
				}
				out = verdict(second)
				require.That(t, out.State == driver.Accepted && out.Outcome == want, out)
				if mode == "finish" || mode == "stop" {
					require.That(t, out.Usage != nil && *out.Usage == (driver.RequestUsage{Input: 30, Output: 10}), out.Usage)
				}
			}
			idle, err := b.(driver.IdleChecker).ConfirmIdle(ctx)
			require.That(t, idle && err == nil, idle, err)
			var prompts []string
			var cancels int
			for _, rec := range readTraceRecords(t, trace) {
				switch rec["event"] {
				case "session/prompt":
					params := rec["params"].(map[string]any)
					require.That(t, params["sessionId"] == b.Source().Key.ID, params)
					blocks := params["prompt"].([]any)
					prompts = append(prompts, blocks[0].(map[string]any)["text"].(string))
				case "session/cancel":
					cancels++
				}
			}
			require.That(t, cancels == wantCancels && slices.Equal(prompts, []string{"overlap:start", text}), prompts, cancels)
		})
	}
}
