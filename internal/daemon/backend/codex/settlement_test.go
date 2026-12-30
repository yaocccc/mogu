//go:build unix

package codex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

// Filter the offline peer's wire output without changing its native state.
// Release the first start ACK at turn/completed to make the order deterministic.
func settlementPeer(t *testing.T, mode string) (*rig, *binding) {
	t.Helper()
	r := setup(t)
	switch mode {
	case "systemError", "systemErrorOnly", "preAckError", "failedACK", "hintFirst", "hintLast", "hintBeforeStart":
		r.config(t, `{"failTurn":true}`)
	case "heldACK", "heldHint", "heldHintLast", "heldSteer":
		r.config(t, `{"startTurnId":"A","holdTurn":true}`)
	}
	wrapper := fmt.Sprintf(`#!/usr/bin/env python3
import json, runpy, sys
mode = %q
class Wire:
    ack = previous = None
    stale_reads = 0
    def flush(self): sys.__stdout__.flush()
    def write(self, line):
        if not line.strip(): return
        frame = json.loads(line)
        result = frame.get('result', {})
        method = frame.get('method')
        def emit(f): print(json.dumps(f), file=sys.__stdout__, flush=True)
        if mode in ('heldACK', 'heldHint', 'heldHintLast', 'heldSteer'):
            if mode == 'heldACK' and 'turn' in result:
                self.ack = frame
                return
            if method == 'turn/started' and self.ack:
                p = frame['params']
                emit(dict(method='turn/completed', params=dict(p, turn=dict(p['turn'], status='completed'))))
                return emit(frame)
            if method == 'item/completed' and self.ack:
                emit(frame)
                return emit(self.ack)
            if method == 'turn/started':
                self.previous = frame
                return
            # Withhold the primary start until the first post-ACK read or steer.
            if self.previous and ('turnId' if mode == 'heldSteer' else 'thread') in result:
                p = self.previous['params']
                hint = dict(method='thread/status/changed', params=dict(threadId=p['threadId'], status=dict(type='systemError')))
                if mode == 'heldHint': emit(hint)
                emit(dict(method='turn/completed', params=dict(p, turn=dict(p['turn'], status='completed'))))
                emit(self.previous)
                if mode == 'heldHintLast':
                    emit(hint)
                    emit(dict(method='thread/status/changed', params=dict(threadId=p['threadId'], status=dict(type='active'))))
                self.previous = None
            return emit(frame)
        if mode in ('compactUnreadable', 'compactLostRead') and result.get('thread', {}).get('turns'):
            emit(dict(id=frame['id'], error=dict(code=-32603, message='read unavailable')))
            return
        if mode == 'compactNoItem':
            if method == 'item/completed': return
            if method == 'turn/completed':
                p = frame['params']
                other = dict(p['turn'], status='failed' if p['turn']['status'] != 'failed' else 'interrupted')
                emit(dict(frame, params=dict(p, threadId='other', turn=other)))
                for key in ('other', ''):
                    emit(dict(frame, params=dict(p, turn=dict(other, id=key))))
        if mode == 'compactConflict' and method == 'turn/completed':
            frame['params']['turn']['error'] = dict(message='inconsistent')
        if 'turn' in result:
            if not self.previous:
                self.ack = frame
                return
            if mode == 'early':
                old = self.previous['params']
                emit(dict(method='turn/started', params=dict(old, turn=dict(old['turn'], status='inProgress'))))
                emit(self.previous)
            if mode == 'reusedACK': result['turn'] = self.previous['params']['turn']
        if self.previous and mode == 'reusedACK' and method: return
        if self.ack and method == 'turn/started' and mode not in ('systemError', 'systemErrorOnly', 'failedACK', 'liveError', 'readError', 'readFailed', 'notificationConflict'): return
        if self.ack and method == 'turn/completed':
            ack, self.ack, self.previous = self.ack, None, frame
            p = frame['params']
            if mode in ('early', 'earlyExit', 'staleEarlyExit', 'conflictingACK', 'wrongACK', 'wrongStatus'):
                emit(frame)
                emit(frame)
                if mode == 'conflictingACK': ack['result']['turnId'] = 'different'
                if mode == 'wrongACK': ack['result']['turn']['id'] = 'different'
                if mode == 'wrongStatus': ack['result']['turn']['status'] = 'failed'
            elif mode == 'lateStart':
                emit(frame)
                emit(dict(method='turn/started', params=dict(p, turn=dict(p['turn'], status='inProgress'))))
            elif mode in ('hintFirst', 'hintLast', 'hintBeforeStart'):
                return emit(ack)
            elif mode in ('liveError', 'readError', 'readFailed', 'earlyError', 'notificationConflict'):
                if mode in ('liveError', 'earlyError'): p['turn']['error'] = dict(message='not a success')
                emit(frame)
            elif mode in ('systemError', 'systemErrorOnly', 'preAckError'):
                if mode == 'systemErrorOnly': emit(ack)
                emit(dict(method='thread/status/changed', params=dict(threadId=p['threadId'], status=dict(type='systemError'))))
                if mode == 'systemErrorOnly': return
                if mode != 'preAckError': emit(frame)
            else:
                if mode == 'wrongThread': emit(dict(frame, params=dict(p, threadId='other')))
                if mode == 'wrongTurn': emit(dict(frame, params=dict(p, turn=dict(p['turn'], id='other'))))
                ack['result']['turn']['status'] = p['turn']['status']
            emit(ack)
            if mode == 'earlyExit': sys.exit(0)
            return
        if self.previous and 'thread' in result:
            thread = result['thread']
            if mode in ('hintFirst', 'hintLast', 'hintBeforeStart'):
                # The test's read triggers the first event after ACK. Cross the
                # resulting failed proof with the other source of evidence.
                p = self.previous['params']
                hint = dict(method='thread/status/changed', params=dict(threadId=p['threadId'], status=dict(type='systemError')))
                early = dict(self.previous, params=dict(p, turn=dict(id=p['turn']['id'], status='completed')))
                if not self.stale_reads:
                    self.stale_reads += 1
                    emit(hint if mode == 'hintFirst' else early)
                    return emit(frame)
                self.previous = None
                start = dict(method='turn/started', params=dict(p, turn=dict(id=p['turn']['id'], status='inProgress')))
                if mode == 'hintLast': emit(start)
                emit(early if mode == 'hintFirst' else hint)
                if mode == 'hintBeforeStart': emit(start)
                return emit(dict(id=frame['id'], error=dict(code=-32603, message='read unavailable')))
            if mode in ('lateExit', 'readMiss'):
                emit(self.previous)
                if mode == 'lateExit': sys.exit(0)
                self.previous = None
                emit(dict(id=frame['id'], error=dict(code=-32603, message='read unavailable')))
                return
            if mode in ('systemError', 'systemErrorOnly', 'preAckError'): thread['status'] = dict(type='systemError')
            if mode == 'wrongSession': thread['sessionId'] = 'other'
            if thread.get('turns'):
                last = thread['turns'][-1]
                if mode == 'staleEarlyExit':
                    thread['status'] = dict(type='active')
                    last['status'] = 'inProgress'
                    self.stale_reads += 1
                    emit(frame)
                    if self.stale_reads == 3: sys.exit(0)
                    return
                if mode == 'wrongThread': thread['id'] = 'other'
                if mode == 'wrongTurn': last['id'] = 'other'
                if mode in ('inProgress', 'failed'): last['status'] = mode
                if mode in ('completedFailed', 'failedCompleted', 'completedTwice'):
                    p = self.previous['params']
                    failed = dict(self.previous, params=dict(p, turn=dict(p['turn'], status='failed')))
                    emit(failed if mode == 'failedCompleted' else self.previous)
                    emit(failed if mode == 'completedFailed' else self.previous)
                    emit(frame)
                    sys.exit(0)
                if mode == 'notificationConflict':
                    p = self.previous['params']
                    emit(dict(self.previous, params=dict(p, turn=dict(p['turn'], error=dict(message='inconsistent')))))
                    emit(frame)
                    sys.exit(0)
                if mode == 'queuedConflict':
                    # The pump must retain this read even if it drains the
                    # matching notification first and the peer then exits.
                    last['status'] = 'failed'
                    emit(self.previous)
                    emit(frame)
                    sys.exit(0)
                if mode == 'readFailed': last['status'] = 'failed'
                if mode == 'readError': last['error'] = dict(message='not a success')
        emit(frame)
sys.stdout = Wire()
runpy.run_path(%q, run_name='__main__')
`, mode, r.d.bin)
	r.d.bin = filepath.Join(r.root, "settlement-peer")
	require.NoError(t, os.WriteFile(r.d.bin, []byte(wrapper), 0700))
	b := r.open(t, nil)
	waitKind(t, b, driver.IdentityReady)
	return r, b
}

func TestThreadStatusIsNotTurnEvidence(t *testing.T) {
	b := newCmdBinding()
	for _, status := range []string{"systemError", "idle"} {
		body := `{"threadId":"thread","status":{"type":"` + status + `"}}`
		require.That(t, b.event(rpc.Event{Method: "thread/status/changed", Params: []byte(body)}), "status disconnected pump", status)
		require.That(t, b.active == "turn-1" && b.ended == "" && len(b.events) == 0, "status settled turn", status)
	}
}

func TestStartSettlement(t *testing.T) {
	for _, mode := range []string{"early", "earlyExit", "staleEarlyExit", "terminalACK", "failedACK", "systemError"} {
		t.Run(mode, func(t *testing.T) {
			r, b := settlementPeer(t, mode)
			rec, err := b.Send(t.Context(), input("first"))
			require.That(t, err == nil && rec.State == driver.Accepted && rec.TurnID != "", rec, err)
			exiting := mode == "earlyExit" || mode == "staleEarlyExit"
			if !exiting {
				stable := waitKind(t, b, driver.HistoryStable)
				require.That(t, stable.TurnID == rec.TurnID && stable.ItemID != "" && len(b.UserCursors(rec.TurnID)) == 1, stable)
			}
			end := waitKind(t, b, driver.TurnEnded)
			want := driver.TurnCompleted
			if mode == "failedACK" || mode == "systemError" {
				want = driver.TurnFailed
			}
			require.That(t, end.Source == b.Source() && end.TurnID == rec.TurnID && end.Outcome == want, end)
			if exiting {
				return
			}
			idle, err := b.ConfirmIdle(t.Context())
			require.That(t, err == nil && idle == (mode != "systemError"), idle, err)
			if mode == "systemError" {
				next, err := b.Send(t.Context(), input("still not idle"))
				require.That(t, errors.Is(err, driver.ErrBusy) && next.State == driver.NotWritten && r.count(t, "turn/start") == 1, next, err)
				return
			}
			r.config(t, `{}`)
			// Replay the first ID even after another turn has ended.
			for n := 2; n <= 3; n++ {
				next, err := b.Send(t.Context(), input("explicit next"))
				require.That(t, err == nil && next.State == driver.Accepted && next.TurnID != rec.TurnID, next, err)
				end = waitKind(t, b, driver.TurnEnded)
				require.That(t, end.TurnID == next.TurnID && end.Outcome == driver.TurnCompleted && r.count(t, "turn/start") == n, end)
			}
		})
	}
}

func TestProvisionalTurnReadback(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want driver.TurnOutcome
	}{
		{"lateStart", driver.TurnCompleted},
		{"hintFirst", driver.NoTurnEvidence},
		{"hintLast", driver.TurnFailed},
		{"hintBeforeStart", driver.TurnFailed},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			r, b := settlementPeer(t, tc.mode)
			rec, err := b.Send(t.Context(), input("one turn"))
			require.That(t, err == nil && rec.State == driver.Accepted && rec.TurnID != "", rec, err)
			if tc.mode != "lateStart" {
				_, err = b.owned(t.Context())
				require.NoError(t, err)
			}
			replayEnd(t, b, rec.TurnID, tc.want)
			idle, err := b.ConfirmIdle(t.Context())
			require.That(t, err == nil && idle && r.count(t, "turn/start") == 1, idle, err)
		})
	}
}

func TestTerminalReadbackBoundary(t *testing.T) {
	for _, mode := range []string{"lateExit", "readMiss", "systemErrorOnly", "preAckError"} {
		t.Run(mode, func(t *testing.T) {
			r, b := settlementPeer(t, mode)
			rec, err := b.Send(t.Context(), input("one turn"))
			require.That(t, err == nil && rec.State == driver.Accepted && rec.TurnID != "", rec, err)
			if mode == "readMiss" {
				// The notification can still obtain its own history proof.
				require.That(t, waitKind(t, b, driver.HistoryStable).TurnID == rec.TurnID)
			}
			end := waitKind(t, b, driver.TurnEnded)
			want := driver.TurnCompleted
			if mode == "systemErrorOnly" || mode == "preAckError" {
				want = driver.TurnFailed
				idle, err := b.ConfirmIdle(t.Context())
				require.That(t, err == nil && !idle, err)
			}
			require.That(t, end.TurnID == rec.TurnID && end.Outcome == want && r.count(t, "turn/start") == 1, end.Outcome)
		})
	}
}

func TestQueuedTerminalPair(t *testing.T) {
	for _, mode := range []string{"completedFailed", "failedCompleted", "completedTwice", "notificationConflict"} {
		t.Run(mode, func(t *testing.T) {
			r, b := settlementPeer(t, mode)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			rec, err := b.Send(ctx, input("one turn"))
			require.That(t, err == nil && rec.State == driver.Accepted && rec.TurnID != "", rec, err)
			want, wantStable := driver.NoTurnEvidence, 0
			if mode == "completedTwice" {
				want, wantStable = driver.TurnCompleted, 1
			}
			var ends, stable int
			for {
				select {
				case ev, ok := <-b.Events():
					if !ok {
						require.That(t, ends == 1 && stable == wantStable && r.count(t, "turn/start") == 1, ends, stable)
						return
					}
					switch ev.Kind {
					case driver.HistoryStable:
						stable++
					case driver.TurnEnded:
						ends++
						require.That(t, ev.TurnID == rec.TurnID && ev.Outcome == want, ev.TurnID, ev.Outcome, want)
					}
				case <-ctx.Done():
					t.Fatal("pump did not drain through EOF")
				}
			}
		})
	}
}

func TestConflictingTurnEvidence(t *testing.T) {
	for _, mode := range []string{"liveError", "earlyError", "readFailed", "readError", "queuedConflict"} {
		t.Run(mode, func(t *testing.T) {
			r, b := settlementPeer(t, mode)
			rec, err := b.Send(t.Context(), input("one turn"))
			require.That(t, err == nil && rec.State == driver.Accepted && rec.TurnID != "", rec, err)
			end := waitKind(t, b, driver.TurnEnded)
			require.That(t, end.TurnID == rec.TurnID && end.Outcome == driver.NoTurnEvidence && r.count(t, "turn/start") == 1, end.Outcome)
		})
	}
}

func TestUnknownSteerKeepsPrimaryEvidence(t *testing.T) {
	r, b := openConfigured(t, `{"holdTurn":true}`)
	first, err := b.Send(t.Context(), input("primary"))
	require.That(t, err == nil && first.State == driver.Accepted && first.TurnID != "", first, err)
	require.That(t, waitKind(t, b, driver.TurnStarted).TurnID == first.TurnID)
	// turn/started precedes the fixture's holdTurn check. Wait for its RPC
	// loop to finish turn/start before configuring the steer failure.
	status, err := b.owned(t.Context())
	require.That(t, err == nil && status.Status.Type == "active", status.Status.Type, err)
	// Hold the binding outbox full so systemError is framed by the RPC
	// reader but not observed until the steer has lost its receipt.
	r.config(t, `{"preAckProgress":96,"completeBeforeSteerAck":true,"holdSteerAck":true,"failTurn":true,"stickyError":true,"withholdTerminal":true}`)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	steerCtx, stop := context.WithCancel(ctx)
	defer stop()
	written := make(chan struct{})
	var rec driver.Receipt
	result := make(chan error, 1)
	go func() {
		in := input("append")
		in.Intent, in.OperationID = "steer", "append"
		var err error
		rec, err = b.SendWritten(steerCtx, in, written)
		result <- err
	}()
	<-written
	// The independent metadata response follows the peer's failed turn.
	status, err = b.owned(ctx)
	require.That(t, err == nil && status.Status.Type == "systemError", status.Status.Type, err)
	stop()
	err = <-result
	require.That(t, errors.Is(err, driver.ErrDeliveryUnknown) && rec.State == driver.Unknown && rec.TurnID == "", rec, err)
	b.mu.Lock()
	blocked := b.unknown && b.active == first.TurnID && b.pendingEnd == nil && b.processed < b.c.Received()
	b.mu.Unlock()
	require.That(t, blocked, "status did not lag the uncertain receipt")
	end := waitKind(t, b, driver.TurnEnded)
	require.That(t, end.TurnID == first.TurnID && end.Outcome == driver.TurnFailed, end)
	next, err := b.Send(ctx, input("still fenced"))
	require.That(t, next.State == driver.NotWritten && err != nil, next, err)
	require.That(t, r.count(t, "turn/start") == 1 && r.count(t, "turn/steer") == 1)
	require.NoError(t, b.Close())
	for ev := range b.Events() {
		require.That(t, ev.Kind != driver.TurnEnded, "duplicate terminal", ev.TurnID)
	}
}

func TestConflictingCompactionOutcome(t *testing.T) {
	r, b := settlementPeer(t, "compactConflict")
	err := b.CompactWritten(t.Context(), "", nil)
	require.That(t, errors.Is(err, driver.ErrDeliveryUnknown), err)
	require.That(t, waitKind(t, b, driver.TurnEnded).Outcome == driver.NoTurnEvidence)
	next, err := b.Send(t.Context(), input("not admitted"))
	require.That(t, err != nil && next.State == driver.NotWritten, next, err)
	require.That(t, r.count(t, "thread/compact/start") == 1 && r.count(t, "turn/start") == 0)
}

func TestRejectsUnsolicitedTurnReplay(t *testing.T) {
	r, b := openConfigured(t, `{"announcePrior":true,"repeatTerminal":true}`)
	rec, err := b.Send(t.Context(), input("new request"))
	require.That(t, errors.Is(err, driver.ErrDeliveryUnknown) && rec.State == driver.Unknown && rec.TurnID == "", rec, err)
	require.NoError(t, b.Close())
	for ev := range b.Events() {
		require.That(t, ev.Kind != driver.TurnEnded && ev.Kind != driver.HistoryStable, ev.Kind)
	}
	require.That(t, r.count(t, "turn/start") == 1)
}

func TestStartSettlementRequiresProof(t *testing.T) {
	for _, mode := range []string{"inProgress", "failed", "wrongThread", "wrongTurn", "wrongSession"} {
		t.Run(mode, func(t *testing.T) {
			r, b := settlementPeer(t, mode)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			rec, err := b.Send(ctx, input("ACK is not outcome"))
			require.That(t, err == nil && rec.State == driver.Accepted && rec.TurnID != "", rec, err)
			for {
				select {
				case ev, ok := <-b.Events():
					if !ok {
						next, err := b.Send(ctx, input("must not dispatch"))
						require.That(t, err != nil && next.State == driver.NotWritten && r.count(t, "turn/start") == 1, next, err)
						return
					}
					require.That(t, ev.Kind != driver.TurnEnded && ev.Kind != driver.HistoryStable, "unverified terminal", ev)
				case <-ctx.Done():
					t.Fatal("unverified terminal ACK stranded the binding")
				}
			}
		})
	}
}

func TestStartSettlementConflicts(t *testing.T) {
	for _, mode := range []string{"conflictingACK", "wrongACK", "reusedACK", "wrongStatus"} {
		t.Run(mode, func(t *testing.T) {
			r, b := settlementPeer(t, mode)
			starts := 1
			if mode == "reusedACK" {
				first, err := b.Send(t.Context(), input("first"))
				require.That(t, err == nil && first.State == driver.Accepted && waitKind(t, b, driver.TurnEnded).TurnID == first.TurnID, first, err)
				starts++
			}
			rec, err := b.Send(t.Context(), input("conflicting receipt"))
			require.That(t, errors.Is(err, driver.ErrDeliveryUnknown) && rec.State == driver.Unknown && rec.TurnID == "", rec, err)
			next, err := b.Send(t.Context(), input("must not dispatch"))
			require.That(t, err != nil && next.State == driver.NotWritten && r.count(t, "turn/start") == starts, next, err)
			require.NoError(t, b.Close())
			for ev := range b.Events() {
				require.That(t, ev.Kind != driver.TurnEnded && ev.Kind != driver.HistoryStable, ev)
			}
		})
	}
}
