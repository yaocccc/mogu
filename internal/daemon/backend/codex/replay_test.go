//go:build unix

package codex

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func replayEnd(t *testing.T, b *binding, turn string, want driver.TurnOutcome) {
	t.Helper()
	stable := false
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case ev, ok := <-b.Events():
			require.That(t, ok && ev.Source == b.Source(), "lost stream", ev)
			require.That(t, ev.TurnID == "" || ev.TurnID == turn, "foreign event", ev)
			switch ev.Kind {
			case driver.HistoryStable:
				require.That(t, !stable && ev.TurnID == turn && ev.ItemID != "", ev)
				stable = true
			case driver.TurnEnded:
				require.That(t, stable && ev.TurnID == turn && ev.Outcome == want, stable, ev)
				return
			}
		case <-timer.C:
			t.Fatal("no terminal for", turn)
		}
	}
}

const compactBurst = `{"beforeCompactIDs":["X","1","2","3","4","5","6","7","8","9","10","11","12","13","14","15","16","16"],"replayCompactStart":"16","completeBeforeCompactAck":true}`

func TestUnmatchedTerminalReplay(t *testing.T) {
	for _, tc := range []struct{ name, config string }{
		{"early", `{"startTurnId":"A","beforeStartedIDs":["X"],"startAckAfterEnd":"inProgress"}`},
		{"multiple", `{"startTurnId":"A","beforeStartedIDs":["Y","X","X","Z"],"startAckAfterEnd":"matching"}`},
		{"matching", `{"startTurnId":"A","beforeStartedIDs":["X","A","A"],"startAckAfterEnd":"inProgress"}`},
		{"candidate", `{"startTurnId":"A","afterStartedIDs":["X"],"startAckAfterEnd":"matching"}`},
		// Keep holdTurn set: the peer still reads it after returning the start ACK.
		{"steer", `{"startTurnId":"A","holdTurn":true,"beforeSteerAckIDs":["X"],"completeBeforeSteerAck":true,"holdSteerAck":true}`},
		{"compact", `{"afterStartedIDs":["X"],"completeBeforeCompactAck":true}`},
		{"beforeCompact", compactBurst},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, b := openConfigured(t, tc.config)
			ctx := t.Context()
			starts, steers, compacts := 1, 0, 0
			if tc.name == "compact" || tc.name == "beforeCompact" {
				starts, compacts = 0, 1
				require.NoError(t, b.CompactWritten(ctx, "", nil))
				end := waitKind(t, b, driver.TurnEnded)
				require.That(t, end.TurnID != "X" && end.Outcome == driver.TurnCompleted, end)
			} else {
				first, err := b.Send(ctx, input("first"))
				require.That(t, err == nil && first.State == driver.Accepted && first.TurnID == "A", first, err)
				if tc.name == "steer" {
					steers++
					in := input("steer")
					in.Intent = "steer"
					var rec driver.Receipt
					done := make(chan error, 1)
					go func() {
						var e error
						rec, e = b.Send(ctx, in)
						done <- e
					}()
					replayEnd(t, b, "A", driver.TurnCompleted)
					require.NoError(t, os.WriteFile(filepath.Join(r.home, "release-steer-ack"), nil, 0600))
					require.NoError(t, <-done)
					require.That(t, rec.State == driver.Accepted && rec.TurnID == "A", rec)
				} else {
					replayEnd(t, b, "A", driver.TurnCompleted)
				}
			}
			idle, err := b.ConfirmIdle(ctx)
			require.That(t, idle && err == nil && r.count(t, "turn/start") == starts, idle, err)
			if tc.name == "multiple" {
				b.mu.Lock()
				allPrior := b.settled["X"] == "prior" && b.settled["Y"] == "prior" && b.settled["Z"] == "prior"
				b.mu.Unlock()
				require.That(t, allPrior, "lost an unmatched ID")
			}
			r.config(t, `{"replayCompletion":"X"}`)
			rec, err := b.Send(ctx, input("second"))
			if rec.State == driver.Accepted {
				end := waitKind(t, b, driver.TurnEnded)
				t.Fatalf("accepted %s, ended %s (%s), starts: %d", rec.TurnID, end.TurnID, end.Outcome, r.count(t, "turn/start"))
			}
			require.That(t, errors.Is(err, driver.ErrDeliveryUnknown) && rec.State == driver.Unknown && rec.TurnID == "", rec, err)
			next, err := b.Send(ctx, input("fenced"))
			require.That(t, err != nil && next.State == driver.NotWritten, next, err)
			require.That(t, r.count(t, "turn/start") == starts+1 && r.count(t, "turn/steer") == steers && r.count(t, "thread/compact/start") == compacts)
			require.NoError(t, b.Close())
			for ev := range b.Events() {
				require.That(t, ev.TurnID != "X" && ev.Kind != driver.TurnEnded && ev.Kind != driver.HistoryStable, ev)
			}
		})
	}
}

func resumeWithPriors(t *testing.T, n int) (*rig, *binding) {
	t.Helper()
	r := setup(t)
	seed := r.open(t, nil)
	key := seed.Source().Key
	require.NoError(t, seed.Close())
	r.config(t, fmt.Sprintf(`{"resumePriorCount":%d}`, n))
	b := r.open(t, &key)
	waitKind(t, b, driver.IdentityReady)
	return r, b
}

func checkFullGuard(t *testing.T, b *binding) {
	t.Helper()
	idle, err := b.ConfirmIdle(t.Context())
	require.That(t, idle && err == nil, idle, err)
	idle, err = b.BackgroundIdle(t.Context())
	require.That(t, idle && err == nil, idle, err)
	b.mu.Lock()
	defer b.mu.Unlock()
	require.That(t, len(b.settled) == maxTurnIDs && b.settled["prior-0"] == "prior", len(b.settled))
}

func TestReplayCapacity(t *testing.T) {
	for _, mode := range []string{"resume", "resumeCompact", "live", "early", "compact", "compactBurst"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			prior, starts, compacts := maxTurnIDs, 0, 0
			if mode != "resume" && mode != "resumeCompact" {
				prior--
			}
			r, b := resumeWithPriors(t, prior)
			switch mode {
			case "live", "early":
				starts++
				if mode == "early" {
					r.config(t, `{"beforeStartedIDs":["X"],"afterStartedIDs":["Y"],"startAckAfterEnd":"inProgress"}`)
				}
				rec, err := b.Send(ctx, input("last slot"))
				require.That(t, err == nil && rec.State == driver.Accepted && rec.TurnID != "", rec, err)
				replayEnd(t, b, rec.TurnID, driver.TurnCompleted)
			case "compact", "compactBurst":
				compacts++
				if mode == "compactBurst" {
					r.config(t, compactBurst)
				} else {
					r.config(t, `{"beforeCompactIDs":["X"],"afterStartedIDs":["Y"],"completeBeforeCompactAck":true}`)
				}
				require.NoError(t, b.CompactWritten(ctx, "", nil))
				start := waitKind(t, b, driver.TurnStarted)
				require.That(t, start.TurnID != "" && start.TurnID != "X" && start.TurnID != "Y" && start.TurnID != "16", start)
				replayEnd(t, b, start.TurnID, driver.TurnCompleted)
			}
			checkFullGuard(t, b)
			if mode != "resumeCompact" {
				rec, err := b.Send(ctx, input("over capacity"))
				n := r.count(t, "turn/start")
				require.That(t, err != nil && rec.State == driver.NotWritten && n == starts, rec, err, "starts", n)
			}
			err := b.CompactWritten(ctx, "", nil)
			n := r.count(t, "thread/compact/start")
			require.That(t, err != nil && !errors.Is(err, driver.ErrDeliveryUnknown) && n == compacts, err, "compacts", n)
			checkFullGuard(t, b)
		})
	}
}

func TestCompactReplayBudget(t *testing.T) {
	r, b := resumeWithPriors(t, maxTurnIDs-1)
	// Exhaust even the compact's temporary exclusion budget. It is not
	// safe to drop keys and let an unidentified control appear successful.
	var ids []string
	for i := range maxEarlyTerminals + 1 {
		ids = append(ids, fmt.Sprintf(`"%01024d"`, i))
	}
	r.config(t, `{"beforeCompactIDs":[`+strings.Join(ids, ",")+`],"completeBeforeCompactAck":true}`)
	err := b.CompactWritten(t.Context(), "", nil)
	require.That(t, errors.Is(err, driver.ErrDeliveryUnknown), err)
	require.That(t, r.count(t, "thread/compact/start") == 1)
	require.NoError(t, b.Close())
	for ev := range b.Events() {
		require.That(t, ev.Kind != driver.TurnStarted && ev.Kind != driver.TurnEnded && ev.Kind != driver.HistoryStable, ev.Kind)
	}
}

func TestReplayCapacityIngress(t *testing.T) {
	for _, prior := range []int{maxTurnIDs - 1, maxTurnIDs} {
		t.Run(fmt.Sprint(prior), func(t *testing.T) {
			r, b := resumeWithPriors(t, prior)
			// An unsolicited turn arrives during the ownership read, before admission.
			r.config(t, `{"announcePrior":true}`)
			rec, err := b.Send(t.Context(), input("crossed by a notification"))
			require.That(t, err != nil && rec.State == driver.NotWritten && r.count(t, "turn/start") == 0, rec, err)
			checkFullGuard(t, b)
		})
	}
}

func TestReplayCapacityExceededOnResume(t *testing.T) {
	r := setup(t)
	seed := r.open(t, nil)
	key := seed.Source().Key
	require.NoError(t, seed.Close())
	r.config(t, fmt.Sprintf(`{"resumePriorCount":%d}`, maxTurnIDs+1))
	b, err := r.d.Open(t.Context(), driver.OpenRequest{Epoch: 4, CWD: r.cwd, Resume: &key})
	if b != nil {
		t.Cleanup(func() { require.NoError(t, b.Close()) })
	}
	require.That(t, b == nil && errors.Is(err, driver.ErrHistory) && r.count(t, "turn/start") == 0, err)
}

func TestReplayCapacityActive(t *testing.T) {
	r, b := resumeWithPriors(t, maxTurnIDs-1)
	r.config(t, `{"holdTurn":true,"beforeSteerAckIDs":["foreign"]}`)
	ctx := t.Context()
	first, err := b.Send(ctx, input("last slot"))
	require.That(t, err == nil && first.State == driver.Accepted, first, err)
	waitKind(t, b, driver.TurnStarted)
	in := input("same slot")
	in.Intent = "steer"
	rec, err := b.Send(ctx, in)
	require.That(t, err == nil && rec.State == driver.Accepted && rec.TurnID == first.TurnID, rec, err)
	// The foreign completion precedes the steer ACK. Fence it before checking admission.
	require.NoError(t, b.drain(ctx))
	rec, err = b.Send(ctx, in)
	require.That(t, err != nil && rec.State == driver.NotWritten && r.count(t, "turn/steer") == 1, rec, err)
	require.NoError(t, b.StopOperation(ctx, in.OperationID, first.TurnID))
	replayEnd(t, b, first.TurnID, driver.TurnInterrupted)
	require.That(t, r.count(t, "turn/start") == 1 && r.count(t, "turn/interrupt") == 1)
	checkFullGuard(t, b)
}
