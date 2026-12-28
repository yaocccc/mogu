//go:build unix

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func TestBurstOutputBeforeApproval(t *testing.T) {
	r, b := openConfigured(t, `{"requests":["command"],"burstOutput":true}`)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	rec, err := b.Send(ctx, input("burst"))
	require.That(t, err == nil && rec.State == driver.Accepted, rec, err)
	// Do not consume any events until the peer has sent all 512 deltas
	// and the approval, and the binding has reached that ingress fence.
	_, err = b.owned(ctx)
	require.NoError(t, err)
	require.NoError(t, b.drain(ctx))
	start := waitKind(t, b, driver.ToolUpdated)
	preview := waitKind(t, b, driver.ToolUpdated)
	require.That(t, start.Text == "" && preview.Text == strings.Repeat("xy", 256) && !preview.Display.Finished, "lost or reordered burst")
	ev := waitKind(t, b, driver.ApprovalRequested)
	cursor, err := native.Cursor(ev.Source.Key, ev.TurnID, ev.ItemID)
	require.NoError(t, err)
	require.That(t, cursor == preview.ItemID && ev.Seq == preview.Seq+1 && ev.TurnID == rec.TurnID, "misordered approval")
	a := keyFor(ev)
	yes := true
	a.Confirmed = &yes
	require.NoError(t, b.Answer(ctx, a))
	checkEnded(t, b, ev)
	clipped := waitKind(t, b, driver.ToolUpdated)
	require.That(t, !clipped.Display.Finished && strings.HasSuffix(clipped.Text, truncated), "missing truncation warning")
	result := waitKind(t, b, driver.ToolUpdated)
	require.That(t, result.ItemID == cursor && result.Text == "fixture output" && result.Display.Finished && !result.Display.Failed, "wrong command result")
	stable := waitKind(t, b, driver.HistoryStable)
	end := waitKind(t, b, driver.TurnEnded)
	require.That(t, end.TurnID == rec.TurnID && end.Outcome == driver.TurnCompleted && r.count(t, "turn/start") == 1, "wrong or replayed turn")
	fresh, err := r.d.load(ctx, b.c, b.src.Key, b.cwd)
	require.NoError(t, err)
	tip := fresh.projection.Tip()
	require.That(t, stable.ItemID == tip.Through && stable.HistoryFingerprint != "" && stable.HistoryFingerprint == tip.Fingerprint, "history did not match native read")
	idle, err := b.ConfirmIdle(ctx)
	require.That(t, idle && err == nil, "ingress fence did not drain", err)
}

func TestStartReceiptAfterTurnEnded(t *testing.T) {
	for _, mode := range []string{"matching", "wrong", "reject", "second", "contradict"} {
		t.Run(mode, func(t *testing.T) {
			r, b := openConfigured(t, `{"startAckAfterEnd":"`+mode+`"}`)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			rec, err := b.Send(ctx, input("completed before ACK"))
			end := waitKind(t, b, driver.TurnEnded)
			require.That(t, end.TurnID != "" && end.Outcome == driver.TurnCompleted, "missing native completion", end)
			if mode == "matching" {
				require.That(t, err == nil && rec.State == driver.Accepted && rec.TurnID == end.TurnID, rec, err)
				idle, err := b.ConfirmIdle(ctx)
				require.That(t, idle && err == nil, "reactivated an ended turn", err)
			} else {
				require.That(t, errors.Is(err, driver.ErrDeliveryUnknown) && rec.State == driver.Unknown && rec.TurnID == "", "trusted contradictory receipt", rec, err)
				next, err := b.Send(ctx, input("must not dispatch"))
				require.That(t, err != nil && next.State == driver.NotWritten, next, err)
			}
			require.That(t, r.count(t, "turn/start") == 1, "replayed an uncertain turn")
		})
	}
}

func TestResumeRejectsOldTerminalACK(t *testing.T) {
	for _, mode := range []string{"legacy", "paginated"} {
		t.Run(mode, func(t *testing.T) {
			r, b := openConfigured(t, `{"historyMode":"`+mode+`"}`)
			first, err := b.Send(t.Context(), input("original"))
			require.That(t, err == nil && waitKind(t, b, driver.TurnEnded).TurnID == first.TurnID, err)
			require.NoError(t, b.Close())
			r.config(t, `{"repeatTerminal":true}`)
			key := b.Source().Key
			next := r.open(t, &key)
			waitKind(t, next, driver.IdentityReady)
			rec, err := next.Send(t.Context(), input("new operation"))
			require.That(t, errors.Is(err, driver.ErrDeliveryUnknown) && rec.State == driver.Unknown && rec.TurnID == "", rec, err)
			require.NoError(t, next.Close())
			for ev := range next.Events() {
				require.That(t, ev.Kind != driver.TurnEnded && ev.Kind != driver.HistoryStable, ev.Kind)
			}
			require.That(t, r.count(t, "turn/start") == 2)
		})
	}
}

func TestConflictingSteerACK(t *testing.T) {
	for _, extra := range []string{`{"threadId":"other"}`, `{"turn":{"id":"other"}}`, `{"turn":{"threadId":"other"}}`} {
		r, b := openConfigured(t, `{"holdTurn":true,"steerConflict":`+extra+`}`)
		first, err := b.Send(t.Context(), input("original"))
		require.That(t, err == nil && first.State == driver.Accepted, first, err)
		waitKind(t, b, driver.TurnStarted)
		in := input("steer")
		in.Intent = "steer"
		rec, err := b.Send(t.Context(), in)
		require.That(t, errors.Is(err, driver.ErrDeliveryUnknown) && rec.State == driver.Unknown && rec.TurnID == "", rec, err)
		require.That(t, r.count(t, "turn/start") == 1 && r.count(t, "turn/steer") == 1)
	}
}

func TestStartReceiptAfterTurnEndedAtExit(t *testing.T) {
	r, b := openConfigured(t, `{"startAckAfterEnd":"exit"}`)
	rec, err := b.Send(t.Context(), input("last turn"))
	end := waitKind(t, b, driver.TurnEnded)
	require.That(t, err == nil && rec.State == driver.Accepted && rec.TurnID == end.TurnID, rec, err)
	require.That(t, r.count(t, "turn/start") == 1, "unexpected retry")
}

func TestExitDrainsTurnAfterStaleRequest(t *testing.T) {
	_, b := openConfigured(t, `{"liveProgress":40,"requests":["command"],"exitAfterRequest":true}`)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	rec, err := b.Send(ctx, input("last turn"))
	require.That(t, err == nil && rec.State == driver.Accepted, rec, err)
	// Leave the request behind the soft watermark until the writer exits.
	select {
	case <-b.c.Done():
	case <-ctx.Done():
		t.Fatal("server did not exit")
	}
	var answer, ended bool
	for {
		select {
		case ev, ok := <-b.Events():
			if !ok {
				require.That(t, answer && ended, "lost native tail", answer, ended)
				return
			}
			require.That(t, ev.Kind != driver.ApprovalRequested, "published a dead request")
			if ev.TurnID == rec.TurnID {
				answer = answer || ev.Kind == driver.MessageUpdated && ev.Text == "fixture answer"
				ended = ended || ev.Kind == driver.TurnEnded && ev.Outcome == driver.TurnCompleted
			}
		case <-ctx.Done():
			t.Fatal("stream did not drain")
		}
	}
}

func TestCodexHistoryUserCursors(t *testing.T) {
	r, b := openConfigured(t, `{"holdTurn":true,"completeBeforeSteerAck":true}`)
	ctx := t.Context()
	first, err := b.Send(ctx, input("same"))
	require.NoError(t, err)
	live := waitKind(t, b, driver.UserUpdated)
	require.That(t, slices.Equal(b.UserCursors(first.TurnID), []string{live.ItemID}), "missing live cursor")
	// The steer is persisted without a user notification.
	in := input("same")
	in.Intent, in.OperationID = "steer", "second"
	steer, err := b.Send(ctx, in)
	require.NoError(t, err)
	stable := waitKind(t, b, driver.HistoryStable)
	require.That(t, first.TurnID == steer.TurnID && stable.TurnID == first.TurnID, stable)
	got := b.UserCursors(stable.TurnID)
	span, err := r.d.ReadProjectedSpan(ctx, b.src.Key, driver.Span{Through: stable.ItemID}, session.TimelinePreparation())
	require.NoError(t, err)
	var want []string
	for _, row := range span.Items {
		if row.Role == "user" {
			want = append(want, row.ID)
		}
	}
	require.That(t, len(want) == 2 && want[0] == live.ItemID && want[0] != want[1] && slices.Equal(got, want), got, want)
}

func TestCompletedBeforeHistoryVisible(t *testing.T) {
	r, b := openConfigured(t, `{"staleTerminalOnce":true}`)
	rec, err := b.Send(t.Context(), input("one turn"))
	require.That(t, err == nil && rec.State == driver.Accepted, rec, err)
	stable := waitKind(t, b, driver.HistoryStable)
	require.That(t, stable.ItemID != "" && stable.TurnID == rec.TurnID && waitKind(t, b, driver.TurnEnded).TurnID == rec.TurnID && r.count(t, "turn/start") == 1, "expected one verified turn", stable)
}

func TestTurnDiagnosticThenFailedAllowsExplicitSubmit(t *testing.T) {
	r, b := openConfigured(t, `{"failTurn":true}`)
	rec, err := b.Send(t.Context(), input("first"))
	require.That(t, err == nil && rec.State == driver.Accepted, rec, err)
	var diagnostic, toolFailed bool
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
events:
	for {
		select {
		case ev, ok := <-b.Events():
			raw, _ := json.Marshal(ev)
			require.That(t, ok && !strings.Contains(string(raw), "SYNTHETIC_PRIVATE_DIAGNOSTIC") && ev.Kind != driver.BindingError, "unsafe live event", ev.Kind)
			switch ev.Kind {
			case driver.TurnDiagnostic:
				diagnostic = ev.TurnID == rec.TurnID && ev.Text == "Codex turn error"
			case driver.ToolUpdated:
				toolFailed = toolFailed || ev.Display != nil && ev.Display.Failed
			case driver.TurnEnded:
				require.That(t, ev.TurnID == rec.TurnID && ev.Outcome == driver.TurnFailed && diagnostic && toolFailed, "unverified failure", ev.Kind)
				break events
			}
		case <-ctx.Done():
			t.Fatal("missing failed terminal")
		}
	}

	span, err := r.d.ReadProjectedSpan(t.Context(), b.src.Key, driver.Span{}, session.TimelinePreparation())
	require.That(t, err == nil && span.Err == nil, "cold read", err)
	raw, _ := json.Marshal(span)
	require.That(t, !strings.Contains(string(raw), "SYNTHETIC_PRIVATE_DIAGNOSTIC") && strings.Contains(string(raw), "MCP tool failed") && strings.Contains(string(raw), "Codex turn error"), "unsafe or missing diagnostic in cold transcript")
	n := r.count(t, "turn/start")
	require.That(t, n == 1, "unexpected resubmission", n)
	r.config(t, `{}`)
	next, err := b.Send(t.Context(), input("explicit second"))
	require.That(t, err == nil && next.State == driver.Accepted && next.TurnID != rec.TurnID && waitKind(t, b, driver.TurnEnded).Outcome == driver.TurnCompleted && r.count(t, "turn/start") == 2, next, err)
}

func TestFilePatchScopeAtApproval(t *testing.T) {
	r, b := openConfigured(t, `{"approvalBeforeAck":true,"requests":["file"],"patchBeforeRequest":true}`)
	ev, ack := pending(t, b)
	require.That(t, strings.Contains(ev.Dialog.Message, "update: "+r.cwd+"/updated.txt") && !strings.Contains(ev.Dialog.Message, "example.txt"), ev.Dialog.Message)
	a := keyFor(ev)
	yes := true
	a.Confirmed = &yes
	require.NoError(t, b.Answer(t.Context(), a))
	checkACK(t, ack)
	waitKind(t, b, driver.TurnEnded)
	require.That(t, r.count(t, "file-accepted") == 1, "missing exact grant")
}

func TestFilePatchInvalidatesOpenApproval(t *testing.T) {
	checkChangedFileScope(t, driver.Answer{Confirmed: new(true)})
}

func TestPreACKDialogRespectsCallerDeadline(t *testing.T) {
	r, b := openConfigured(t, `{"approvalBeforeAck":true,"requests":["command"]}`)
	b.ackWait = 500 * time.Millisecond
	const callerBudget = 1800 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), callerBudget)
	defer cancel()
	ch := make(chan error, 1)
	go func() {
		rec, err := b.Send(ctx, input("expires"))
		if err == nil && rec.State != driver.Accepted {
			err = errors.New("missing receipt")
		}
		ch <- err
	}()
	ev := waitKind(t, b, driver.ApprovalRequested)
	require.That(t, ev.Dialog.TimeoutMS > int(b.ackWait.Milliseconds()) && ev.Dialog.TimeoutMS < int(callerBudget.Milliseconds()), "incorrect UI TTL", ev.Dialog.TimeoutMS)
	checkEnded(t, b, ev)
	checkACK(t, ch)
	require.That(t, r.count(t, "command-denied") == 1 && r.count(t, "turn/start") == 1 && r.count(t, "command-accepted") == 0, "did not safely expire original request")
}

func TestSlowPreACKDialog(t *testing.T) {
	for _, mode := range []string{"lateAnswer", "cancel", "withdraw", "withdrawMissingACK"} {
		t.Run(mode, func(t *testing.T) {
			r := setup(t)
			cfg := `{"approvalBeforeAck":true,"requests":["command"],"ackOnWithdrawal":true}`
			if mode == "withdrawMissingACK" {
				cfg = `{"approvalBeforeAck":true,"requests":["command"]}`
			}
			r.config(t, cfg)
			b := r.open(t, nil)
			ev, ack := pending(t, b)
			// Shorten the watchdog only once the request is actionable so startup
			// doesn't race it. Keep normal reply grace unless the ACK is withheld.
			const short = 150 * time.Millisecond
			b.mu.Lock()
			b.ackBase = time.Now().Add(short)
			if mode == "withdrawMissingACK" {
				b.ackWait = short
			}
			b.signal()
			b.mu.Unlock()
			wait := 2 * short
			require.That(t, time.Duration(ev.Dialog.TimeoutMS)*time.Millisecond > wait, "unusable dialog TTL")
			select {
			case err := <-ack:
				t.Fatal("receipt timed out while actionable", err)
			case <-time.After(wait):
			}
			a := keyFor(ev)
			yes := true
			a.Confirmed = &yes
			switch mode {
			case "withdraw", "withdrawMissingACK":
				require.NoError(t, b.Stop(t.Context()))
				checkEnded(t, b, ev)
				err := b.Answer(t.Context(), a)
				require.That(t, errors.Is(err, driver.ErrNotFound), "withdrawn approval", err)
				require.That(t, r.count(t, "command-accepted")+r.count(t, "command-denied") == 0, "answered withdrawn request")
			default:
				if mode == "cancel" {
					a.Confirmed = nil
					a.Cancelled = true
				}
				require.NoError(t, b.Answer(t.Context(), a))
				checkEnded(t, b, ev)
				action := "command-accepted"
				if mode == "cancel" {
					action = "command-denied"
				}
				require.That(t, r.count(t, action) == 1, "missing native reply", action)
			}
			if mode == "withdrawMissingACK" {
				select {
				case err := <-ack:
					require.That(t, errors.Is(err, driver.ErrDeliveryUnknown), err)
				case <-time.After(2 * time.Second):
					t.Fatal("unbounded missing ACK")
				}
			} else {
				checkACK(t, ack)
			}
			require.That(t, r.count(t, "turn/start") == 1 && r.count(t, "unexpected-answer") == 0, "unexpected write")
		})
	}
}
