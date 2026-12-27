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
	if mode == "systemError" || mode == "systemErrorOnly" || mode == "preAckError" || mode == "failedACK" {
		r.config(t, `{"failTurn":true}`)
	}
	wrapper := fmt.Sprintf(`#!/usr/bin/env python3
import json, runpy, sys
mode = %q
class Wire:
    ack = previous = None
    def flush(self): sys.__stdout__.flush()
    def write(self, line):
        if not line.strip(): return
        frame = json.loads(line)
        result = frame.get('result', {})
        method = frame.get('method')
        def emit(f): print(json.dumps(f), file=sys.__stdout__, flush=True)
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
        if self.ack and method == 'turn/started' and mode not in ('systemError', 'systemErrorOnly', 'failedACK', 'liveError', 'readError', 'readFailed'): return
        if self.ack and method == 'turn/completed':
            ack, self.ack, self.previous = self.ack, None, frame
            p = frame['params']
            if mode in ('early', 'earlyExit', 'conflictingACK', 'wrongACK', 'wrongStatus'):
                emit(frame)
                emit(frame)
                if mode == 'conflictingACK': ack['result']['turnId'] = 'different'
                if mode == 'wrongACK': ack['result']['turn']['id'] = 'different'
                if mode == 'wrongStatus': ack['result']['turn']['status'] = 'failed'
            elif mode in ('liveError', 'readError', 'readFailed', 'earlyError'):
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
            if mode == 'lateExit':
                emit(self.previous)
                sys.exit(0)
            if mode in ('systemError', 'systemErrorOnly', 'preAckError'): thread['status'] = dict(type='systemError')
            if mode == 'wrongSession': thread['sessionId'] = 'other'
            if thread.get('turns'):
                last = thread['turns'][-1]
                if mode == 'wrongThread': thread['id'] = 'other'
                if mode == 'wrongTurn': last['id'] = 'other'
                if mode in ('inProgress', 'failed'): last['status'] = mode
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
	for _, mode := range []string{"early", "earlyExit", "terminalACK", "failedACK", "systemError"} {
		t.Run(mode, func(t *testing.T) {
			r, b := settlementPeer(t, mode)
			rec, err := b.Send(t.Context(), input("first"))
			require.That(t, err == nil && rec.State == driver.Accepted && rec.TurnID != "", rec, err)
			if mode != "earlyExit" {
				stable := waitKind(t, b, driver.HistoryStable)
				require.That(t, stable.TurnID == rec.TurnID && stable.ItemID != "" && len(b.UserCursors(rec.TurnID)) == 1, stable)
			}
			end := waitKind(t, b, driver.TurnEnded)
			want := driver.TurnCompleted
			if mode == "failedACK" || mode == "systemError" {
				want = driver.TurnFailed
			}
			require.That(t, end.Source == b.Source() && end.TurnID == rec.TurnID && end.Outcome == want, end)
			if mode == "earlyExit" {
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

func TestTerminalReadbackBoundary(t *testing.T) {
	for _, mode := range []string{"lateExit", "systemErrorOnly", "preAckError"} {
		t.Run(mode, func(t *testing.T) {
			r, b := settlementPeer(t, mode)
			rec, err := b.Send(t.Context(), input("one turn"))
			require.That(t, err == nil && rec.State == driver.Accepted && rec.TurnID != "", rec, err)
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
