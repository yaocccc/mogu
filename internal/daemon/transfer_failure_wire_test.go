//go:build linux

package daemon_test

import (
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// A selected route can change while the input waits. The destination
// and its budget must still be resolved from that input at dispatch.
func TestMultiBackendDispatchFailClosed(t *testing.T) {
	for _, mode := range []string{"queued", "budget", "missing_source"} {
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
			cfg := fakeTransferConfig(t, cwd, a, b)
			f, _ := recoveryDaemon(t, cfg)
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
				require.That(t, op.LogicalID == meta.LogicalID && op.TargetLogicalID != "" && op.TargetLogicalID != meta.LogicalID && b.Counts().Created == 1 && len(calls) == 1 && strings.Contains(calls[0].Text, "finished after enqueue") && strings.HasSuffix(calls[0].Text, "next") && w.snapshot(h).Meta.SelectedRoute == rs["a"], "wrong frozen route, source tail or selected route")
				return
			}
			require.NoError(t, a.Emit(src, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}))
			w.waitCompleted(t, &op, "prior", time.Second, "source complete")
			pick := callResult[proto.SelectionResult](w, "session.selectRoute", map[string]any{"session": h, "expectedSelectionVersion": meta.SelectionVersion, "routeId": rs["b"]})
			req["routeId"], req["operationId"], req["text"], req["expectedSelectionVersion"] = rs["b"], "switch", "next", pick.SelectionVersion
			reason := "handoff_budget"
			if mode == "missing_source" {
				a.Seed(src.Source().Key.ID, cwd, "gone", nil)
				reason = "handoff_unverified"
			}
			op = callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, req)
			require.That(t, op.State == "failed" && op.Reason == reason && op.TargetLogicalID == "", op)
			replay := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, req)
			require.That(t, replay == op && b.Counts().Opened == 0 && b.Counts().NativeSends == 0 && a.Counts().Writers == 1, replay, b.Counts(), a.Counts())
		})
	}
}
