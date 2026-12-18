//go:build linux

package daemon_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type withheldInput struct{ *captureRouteFake }

func (f withheldInput) ReadAcceptedInput(context.Context, driver.NativeKey, driver.Receipt) (driver.History, driver.Record, error) {
	return driver.History{}, driver.Record{}, driver.ErrHistory
}

// Legacy transfer ledger and prefix failures. TestNativeHandoffFailures
// covers current destination send failures.
func TestMultiBackendDispatchFailClosed(t *testing.T) {
	for _, mode := range []string{"queued", "budget", "missing_source", "negative_receipt", "lost_ack", "unverified"} {
		t.Run(mode, func(t *testing.T) {
			cwd := t.TempDir()
			mk := func(ns string) *captureRouteFake {
				capacity := 32000
				if ns == "b" && mode == "budget" {
					capacity = 8
				}
				return &captureRouteFake{drivertest.New(drivertest.Config{Namespace: ns, ContextBytes: capacity, PublicHistory: []string{"prior", "next", "finished after enqueue"}, Models: []driver.Model{{Provider: "p", ID: ns}}}), make(chan driver.Binding, 2)}
			}
			a, b := mk("a"), mk("b")
			var source driver.Driver = a
			slow := newDelayedRelease(a)
			if mode == "negative_receipt" {
				source = slow
			}
			var target driver.Driver = b
			if mode == "unverified" {
				target = withheldInput{b}
			}
			cfg := fakeTransferConfig(t, cwd, source, target)
			f, stop := legacyRecoveryDaemon(t, cfg)
			w := recoveryPeer(t, f)
			defer w.c.CloseNow()
			rs := w.routesByBackend(cwd)
			open := callResult[proto.SessionOpened](w, "session.new", map[string]string{"creationId": "create", "cwd": cwd, "routeId": rs["a"]})
			h := open.Session.Session
			meta := w.snapshot(h).Meta
			var op proto.OperationStatus
			req := map[string]any{"session": h, "operationId": "prior", "intent": "next", "text": "prior", "routeId": rs["a"], "expectedSelectionVersion": meta.SelectionVersion}
			w.call("session.submit", req, &op)
			src := <-a.opened
			if mode == "queued" {
				turn := op.NativeReceipt
				p := callResult[proto.SelectionResult](w, "session.selectRoute", map[string]any{"session": h, "routeId": rs["b"], "expectedSelectionVersion": meta.SelectionVersion})
				req["routeId"], req["operationId"], req["text"], req["expectedSelectionVersion"] = rs["b"], "frozen", "next", p.SelectionVersion
				w.call("session.submit", req, &op)
				require.That(t, op.State == "queued" && b.Counts().Opened == 0, op)
				w.call("session.selectRoute", map[string]any{"session": h, "routeId": rs["a"], "expectedSelectionVersion": p.SelectionVersion}, &p)
				require.NoError(t, a.AppendAssistant(src.Source().Key, turn, "late", "finished after enqueue"))
				require.NoError(t, a.Emit(src, driver.Event{Kind: driver.TurnEnded, TurnID: turn}))
				waitFor(t, 2*time.Second, "frozen transfer", func() bool {
					w.call("operations.get", map[string]string{"operationId": "frozen"}, &op)
					return op.State == "accepted"
				})
				calls := b.Dispatches()
				require.That(t, len(calls) == 1 && strings.Contains(calls[0].Text, "finished after enqueue") && strings.HasSuffix(calls[0].Text, "next") && w.snapshot(h).Meta.SelectedRoute == rs["a"], "wrong frozen route, source tail or selected route")
				return
			}
			require.NoError(t, a.Emit(src, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}))
			w.waitCompleted(t, &op, "prior", time.Second, "source complete")
			pick := callResult[proto.SelectionResult](w, "session.selectRoute", map[string]any{"session": h, "expectedSelectionVersion": meta.SelectionVersion, "routeId": rs["b"]})
			req["routeId"], req["operationId"], req["text"], req["expectedSelectionVersion"] = rs["b"], "switch", "next", pick.SelectionVersion
			want := "failed"
			switch mode {
			case "missing_source":
				a.Seed(src.Source().Key.ID, cwd, "gone", nil)
			case "negative_receipt":
				b.Plan("switch", drivertest.Script{Reject: errors.New("rejected")})
			case "lost_ack":
				want = "unknown"
				b.Plan("switch", drivertest.Script{AfterAccept: drivertest.Gate{Err: errors.New("EOF")}})
			case "unverified":
				want = "accepted"
			}
			if mode == "negative_receipt" {
				id := w.send("session.submit", req)
				defer slow.unblock()
				select {
				case <-slow.entered:
				case <-time.After(2 * time.Second):
					t.Fatal("source did not start closing")
				}
				reader := recoveryPeer(t, f)
				_ = reader.snapshot(h)
				require.That(t, b.Counts().Opened == 0, "opened target before Close finished")
				slow.unblock()
				w.mustWait(id, &op)
			} else {
				w.call("session.submit", req, &op)
			}
			require.That(t, op.State == want, op)
			before := b.Counts()
			index, e := catalog.Open(cfg.StateDir)
			require.NoError(t, e)
			segs, e := index.Segments(t.Context(), meta.LogicalID)
			require.NoError(t, index.Close())
			wantSegments := 1
			if mode == "unverified" {
				wantSegments = 2
			}
			require.That(t, e == nil && len(segs) == wantSegments, "unaccepted operation published a segment", mode, segs, e)
			w.call("session.submit", req, &op)
			require.That(t, b.Counts().NativeSends == before.NativeSends, "replay wrote twice")
			switch mode {
			case "missing_source", "budget":
				if before.Opened != 0 || a.Counts().Writers != 1 {
					t.Fatal(a.Counts(), before)
				}
			case "negative_receipt":
				require.That(t, before.AcceptedTurns == 0, before)
				req["operationId"] = "new-switch"
				w.call("session.submit", req, &op)
				after := b.Counts()
				require.That(t, op.State == "accepted" && after.Created == before.Created && after.Opened == before.Opened+1 &&
					after.NativeSends == before.NativeSends+1, "retry must reacquire same target exactly once", op, before, after)
			case "lost_ack", "unverified":
				require.That(t, before.AcceptedTurns == 1, before)
				if mode == "unverified" {
					binding := <-b.opened
					require.NoError(t, b.Emit(binding, driver.Event{Kind: driver.MessageUpdated, TurnID: op.NativeReceipt, ItemID: "late", Text: b.Dispatches()[0].Text}))
					require.NoError(t, b.Emit(binding, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}))
					w.waitCompleted(t, &op, "switch", time.Second, "terminal without verification")
					want = "completed"
					require.That(t, !strings.Contains(stringify(w.events), "Historical reference only;"), "unverified prefix in streamed events")
					w.call("session.open", map[string]string{"logicalId": meta.LogicalID}, &open)
					snap := w.snapshot(h)
					raw := stringify(snap)
					require.That(t, !strings.Contains(raw, "Historical reference only;") && strings.Contains(raw, "handoff_unverified"), "unsafe or misleading timeline")
				}
				w.fails(proto.CodeUnavailable, "session.resumePending", map[string]string{"session": h})
				_ = w.c.CloseNow()
				stop()
				f, _ = legacyRecoveryDaemon(t, cfg)
				peer := recoveryPeer(t, f)
				defer peer.c.CloseNow()
				peer.call("session.open", map[string]string{"logicalId": meta.LogicalID}, &open)
				req["session"] = open.Session.Session
				peer.call("session.submit", req, &op)
				cold := peer.snapshot(open.Session.Session)
				if strings.Contains(stringify(cold), "Historical reference only;") || len(cold.Items) == 0 || cold.Items[0].Text != "prior" || op.State != want || b.Counts().NativeSends != 1 || b.Counts().Writers != 0 {
					t.Fatal("recovery replayed or disclosed uncertain target", op, b.Counts())
				}
				if mode == "lost_ack" {
					req["operationId"] = "do-not-retry"
					peer.fails(proto.CodeUnavailable, "session.submit", req)
					require.That(t, b.Counts().NativeSends == 1 && b.Counts().Writers == 0, "unknown delivery granted another send")
				}
			}
		})
	}
}
