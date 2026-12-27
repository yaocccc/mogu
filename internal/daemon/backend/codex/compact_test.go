//go:build unix

package codex

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/require"
)

func TestNativeCompact(t *testing.T) {
	for _, cfg := range []string{`{}`, `{"completeBeforeCompactAck":true,"staleTerminalOnce":true}`} {
		t.Run(cfg, func(t *testing.T) {
			r, b := openConfigured(t, cfg)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			require.NoError(t, b.CompactWritten(ctx, "", nil))
			start := waitKind(t, b, driver.TurnStarted)
			stable := waitKind(t, b, driver.HistoryStable)
			end := waitKind(t, b, driver.TurnEnded)
			require.That(t, start.TurnID != "" && start.TurnID == stable.TurnID && stable.TurnID == end.TurnID && end.Outcome == "completed", start, stable, end)
			h, err := b.ReadLiveHistory(ctx, "")
			require.NoError(t, err)
			require.That(t, h.Compacted && len(h.Records) == 1 && h.Records[0].ID == stable.ItemID && h.Fingerprint == stable.HistoryFingerprint, h)
			require.That(t, r.count(t, "thread/compact/start") == 1 && r.count(t, "turn/start") == 0, "not a single native compaction")
			_, err = b.Send(ctx, input("continue"))
			require.NoError(t, err)
		})
	}
}

func TestCompactFailureAndRejection(t *testing.T) {
	r := setup(t)
	b := r.open(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r.config(t, `{"rejectCompact":true}`)
	require.That(t, errors.Is(b.CompactWritten(ctx, "", nil), driver.ErrUnavailable), "rejection not reported")
	r.config(t, `{"failTurn":true}`)
	err := b.CompactWritten(ctx, "", nil)
	require.That(t, err != nil && !errors.Is(err, driver.ErrDeliveryUnknown), err)
	require.That(t, waitKind(t, b, driver.TurnEnded).Outcome == "failed", "wrong terminal outcome")
	idle, err := b.ConfirmIdle(ctx)
	require.That(t, err == nil && idle, idle, err)
}

func TestCompactWithoutCompletedItem(t *testing.T) {
	for _, outcome := range []driver.TurnOutcome{driver.TurnFailed, driver.TurnInterrupted, driver.TurnCompleted} {
		t.Run(string(outcome), func(t *testing.T) {
			r, b := settlementPeer(t, "compactNoItem")
			switch outcome {
			case driver.TurnFailed:
				r.config(t, `{"failTurn":true}`)
			case driver.TurnInterrupted:
				r.config(t, `{"holdTurn":true}`)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			result := make(chan error, 1)
			go func() { result <- b.CompactWritten(ctx, "", nil) }()
			start := waitKind(t, b, driver.TurnStarted)
			if outcome == driver.TurnInterrupted {
				require.NoError(t, b.Stop(ctx))
			}
			err := <-result
			require.NoError(t, ctx.Err())
			if outcome == driver.TurnCompleted {
				require.That(t, errors.Is(err, driver.ErrDeliveryUnknown), err)
			} else {
				require.That(t, err != nil && !errors.Is(err, driver.ErrDeliveryUnknown), err)
			}
			end := waitKind(t, b, driver.TurnEnded)
			require.That(t, start.TurnID != "" && end.TurnID == start.TurnID && end.Outcome == outcome, start, end)
			idle, err := b.ConfirmIdle(ctx)
			require.That(t, err == nil && idle == (outcome != driver.TurnCompleted), idle, err)
			require.That(t, r.count(t, "thread/compact/start") == 1)
		})
	}
}

// A thread error is not a terminal event. Unlike a normal start, compact
// has only an empty ACK and keeps sending set until it gets a result.
func TestCompactThreadError(t *testing.T) {
	for _, tc := range []struct {
		mode   string
		config string
	}{
		{"terminal", `{"failTurn":true,"stickyError":true}`},
		{"beforeACK", `{"failTurn":true,"stickyError":true,"completeBeforeCompactAck":true,"withholdTerminal":true}`},
		{"compactLostRead", `{"failTurn":true,"stickyError":true}`},
		{"readback", `{"failTurn":true,"stickyError":true,"withholdTerminal":true}`},
		{"compactUnreadable", `{"failTurn":true,"stickyError":true,"withholdTerminal":true}`},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			r, b := settlementPeer(t, tc.mode)
			r.config(t, tc.config)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			err := b.CompactWritten(ctx, "", nil)
			require.NoError(t, ctx.Err())
			require.That(t, err != nil && b.c.Err() == nil, err, b.c.Err())
			if tc.mode == "compactUnreadable" {
				require.That(t, errors.Is(err, driver.ErrDeliveryUnknown), err)
			} else {
				require.That(t, !errors.Is(err, driver.ErrDeliveryUnknown), err)
				start, end := waitKind(t, b, driver.TurnStarted), waitKind(t, b, driver.TurnEnded)
				require.That(t, start.TurnID != "" && end.TurnID == start.TurnID && end.Outcome == driver.TurnFailed, start, end)
			}
			idle, err := b.ConfirmIdle(ctx)
			require.That(t, !idle && err == nil && b.c.Err() == nil, idle, err, b.c.Err())
			rec, err := b.Send(ctx, input("not admitted"))
			require.That(t, err != nil && rec.State == driver.NotWritten, rec, err)
			require.That(t, r.count(t, "thread/compact/start") == 1 && r.count(t, "turn/start") == 0)
		})
	}
}

func TestCompactReceiptAtExit(t *testing.T) {
	for _, mode := range []string{"reject", "complete"} {
		t.Run(mode, func(t *testing.T) {
			r, b := openConfigured(t, `{"compactExit":"`+mode+`"}`)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			result := make(chan error, 1)
			go func() { result <- b.CompactWritten(ctx, "", nil) }()
			select {
			case <-b.c.Done():
			case <-ctx.Done():
				t.Fatal("server did not exit")
			}
			// The reply is in, but turn/started is still behind the backlog.
			select {
			case err := <-result:
				t.Fatal("settled before prior frames", err)
			case <-time.After(100 * time.Millisecond):
			}
			waitKind(t, b, driver.TurnStarted)
			err := <-result
			if mode == "reject" {
				require.That(t, errors.Is(err, driver.ErrDeliveryUnknown), err)
			} else {
				require.NoError(t, err)
				require.That(t, waitKind(t, b, driver.TurnEnded).Outcome == driver.TurnCompleted)
			}
			require.That(t, r.count(t, "thread/compact/start") == 1)
		})
	}
}

func TestCompactUnknownNoReplay(t *testing.T) {
	for _, cfg := range []string{`{"lostTurnAck":true}`, `{"withholdTerminal":true}`} {
		t.Run(cfg, func(t *testing.T) {
			r, b := openConfigured(t, cfg)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			result := make(chan error, 1)
			go func() { result <- b.CompactWritten(ctx, "", nil) }()
			if cfg == `{"withholdTerminal":true}` {
				waitKind(t, b, driver.TurnStarted)
				cancel()
			}
			err := <-result
			require.That(t, errors.Is(err, driver.ErrDeliveryUnknown), err)
			err = b.CompactWritten(t.Context(), "", nil)
			require.That(t, err != nil && r.count(t, "thread/compact/start") == 1, "allowed another write after unknown delivery", err)
		})
	}
}

func TestControllerCompactExcludesSendsAndAllowsStop(t *testing.T) {
	r := setup(t)
	r.config(t, `{"holdTurn":true}`)
	reg, err := driver.NewRegistry(driver.Instance{ID: "native", Kind: "codex", Health: driver.Ready, Driver: r.d})
	require.NoError(t, err)
	var c execution.Controller
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s, err := c.Open(ctx, reg, "native", driver.OpenRequest{Epoch: 1, CWD: r.cwd})
	require.NoError(t, err)
	defer s.Close()
	result := make(chan error, 1)
	go func() { result <- s.Compact(ctx, "") }()
	for _, kind := range []driver.EventKind{driver.IdentityReady, driver.TurnStarted} {
		select {
		case e := <-s.Events():
			require.That(t, e.Kind == kind, e)
		case err := <-result:
			t.Fatal("premature completion", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	require.That(t, errors.Is(s.Compact(ctx, ""), driver.ErrBusy), "concurrent compact allowed")
	rec, err := s.Send(ctx, input("busy"))
	require.That(t, errors.Is(err, driver.ErrBusy) && rec.State == driver.NotWritten, rec, err)
	require.NoError(t, s.Stop(ctx))
	err = <-result
	require.That(t, err != nil && !errors.Is(err, driver.ErrDeliveryUnknown), err)
	require.That(t, r.count(t, "thread/compact/start") == 1 && r.count(t, "turn/interrupt") == 1, "wrong native call counts")
}
