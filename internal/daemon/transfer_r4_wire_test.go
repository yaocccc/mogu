//go:build linux

package daemon_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/proto"
)

// Model a full authenticated old thread, independently from the capacity
// advertised for a new one. The large original task is mandatory on a fresh target.
type fullR4Target struct {
	*captureRouteFake
	limited bool
}

func (f fullR4Target) PrefixBudget(ctx context.Context, cwd string, in driver.Input) (int, error) {
	if f.limited {
		return 500, nil
	}
	return f.Fake.PrefixBudget(ctx, cwd, in)
}
func (fullR4Target) CheckTransferCapacity(context.Context, driver.NativeKey, string, driver.Input) error {
	return handoff.ErrBudget
}

func TestR4TransferBoundaries(t *testing.T) {
	for _, mode := range []string{"source_flush", "second_unknown", "reuse_full", "both_full", "stream"} {
		t.Run(mode, func(t *testing.T) {
			cwd := t.TempDir()
			task := strings.Repeat("initial task ", 50)
			g := new(drivertest.WriterGauge)
			mk := func(id string) *captureRouteFake {
				return &captureRouteFake{drivertest.New(drivertest.Config{Namespace: id, PublicHistory: []string{task, "middle task", "external flush"}, ContextBytes: 65536, Gauge: g, Models: []driver.Model{{Provider: "p", ID: id}}}), make(chan driver.Binding, 4)}
			}
			a, b, c := mk("a"), mk("b"), mk("c")
			slow := newDelayedRelease(a)
			var ad driver.Driver = a
			switch mode {
			case "source_flush":
				ad = slow
			case "both_full", "reuse_full":
				ad = fullR4Target{a, mode == "both_full"}
			}
			reg, err := driver.NewRegistry(driver.Instance{ID: "a", Kind: "fake", Health: driver.Ready, Driver: ad}, driver.Instance{ID: "b", Kind: "fake", Health: driver.Ready, Driver: b}, driver.Instance{ID: "c", Kind: "fake", Health: driver.Ready, Driver: c})
			if err != nil {
				t.Fatal(err)
			}
			cfg := daemon.Config{Token: "secret", Cwd: cwd, StateDir: cwd + "/state", Backends: reg, NoPlanUsage: true}
			f, stop := recoveryDaemon(t, cfg)
			peer := recoveryPeer(t, f)
			defer slow.unblock()
			var preview proto.ModelsPreviewResult
			peer.call("models.preview", map[string]string{"cwd": cwd}, &preview)
			routes := map[string]string{}
			for _, r := range preview.Routes {
				routes[r.BackendID] = r.RouteID
			}
			var opened proto.SessionOpened
			peer.call("session.new", map[string]string{"creationId": "r4-create", "routeId": routes["a"], "cwd": cwd}, &opened)
			h := opened.Session.Session
			v := peer.snapshot(h).Meta.SelectionVersion
			req := func(id, route, text string) map[string]any {
				return map[string]any{"session": h, "operationId": id, "routeId": routes[route], "expectedSelectionVersion": v, "text": text, "intent": "next"}
			}
			selectRoute := func(route string) {
				var sel proto.SelectionResult
				peer.call("session.selectRoute", map[string]any{"session": h, "routeId": routes[route], "expectedSelectionVersion": v}, &sel)
				v = sel.SelectionVersion
			}
			var op proto.OperationStatus
			settle := func(adapter *captureRouteFake, binding driver.Binding, id string) {
				if op.State != "accepted" {
					t.Fatal(op)
				}
				if err := adapter.Emit(binding, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}); err != nil {
					t.Fatal(err)
				}
				waitFor(t, 3*time.Second, id, func() bool {
					peer.call("operations.get", map[string]string{"operationId": id}, &op)
					return op.State == "completed"
				})
			}
			appendOutside := func(adapter *captureRouteFake, key driver.NativeKey, body string) {
				hist, err := adapter.ReadHistory(t.Context(), key, driver.Span{})
				if err != nil {
					t.Fatal(err)
				}
				adapter.Seed(key.ID, cwd, "outside", append(hist.Records, driver.Record{ID: "outside", Parent: hist.Through, Role: "assistant", Text: body}))
			}
			peer.call("session.submit", req("first", "a", task), &op)
			source := <-a.opened
			settle(a, source, "first")
			selectRoute("b")
			middle := req("middle", "b", "middle task")
			if mode == "source_flush" {
				id := peer.send("session.submit", middle)
				select {
				case <-slow.entered:
				case <-time.After(3 * time.Second):
					t.Fatal("source not closing")
				}
				appendOutside(a, source.Source().Key, "external flush")
				slow.unblock()
				if err := peer.wait(id, &op); err != nil {
					t.Fatal(err)
				}
				peer.call("session.submit", middle, &op)
				if op.State != "failed" || op.Reason != "source_tail_unverified" || b.Counts().NativeSends != 0 {
					t.Fatal(op, b.Counts())
				}
				peer.call("session.submit", req("new-id", "b", "middle task"), &op)
				if op.State != "accepted" || len(b.Dispatches()) != 1 || !strings.Contains(b.Dispatches()[0].Text, "external flush") {
					t.Fatal("new ID did not rebuild", op)
				}
				return
			}
			peer.call("session.submit", middle, &op)
			bb := <-b.opened
			if mode == "stream" {
				waitFor(t, 3*time.Second, "verified middle segment", func() bool { return strings.Contains(stringify(peer.snapshot(h).Items), "middle task") })
				reads := a.HistoryReads(source.Source().Key)
				for _, body := range []string{"stream delta one", "stream delta two"} {
					if err := b.Emit(bb, driver.Event{Kind: driver.MessageUpdated, TurnID: op.NativeReceipt, ItemID: "in-flight", Text: body, Display: &driver.DisplayUpdate{}}); err != nil {
						t.Fatal(err)
					}
					waitFor(t, 3*time.Second, "actual streamed projection", func() bool { return strings.Contains(stringify(peer.snapshot(h).Items), body) })
				}
				// A second client reopening the running session joins the handle's
				// live projection: no older cold read replaces it, no sealed rescan.
				other := recoveryPeer(t, f)
				var again proto.SessionOpened
				other.call("session.open", map[string]string{"logicalId": opened.Session.LogicalID}, &again)
				if again.Session.Session != h || !strings.Contains(stringify(other.snapshot(h).Items), "stream delta two") {
					t.Fatal("reopen replaced the live projection")
				}
				if delta := a.HistoryReads(source.Source().Key) - reads; delta != 0 {
					t.Fatal("sealed native reads during stream", delta)
				}
				settle(b, bb, "middle")
				return
			}
			settle(b, bb, "middle")
			if mode == "second_unknown" {
				selectRoute("c")
				c.Plan("third", drivertest.Script{AfterAccept: drivertest.Gate{Err: errors.New("lost ACK")}})
				peer.call("session.submit", req("third", "c", "third task"), &op)
				if op.State != "unknown" {
					t.Fatal(op)
				}
				appendOutside(b, bb.Source().Key, "external suffix after lost ACK")
				stop()
				f, _ = recoveryDaemon(t, cfg)
				peer = recoveryPeer(t, f)
				peer.call("session.open", map[string]string{"logicalId": opened.Session.LogicalID}, &opened)
				raw := stringify(peer.snapshot(opened.Session.Session).Items)
				if !strings.Contains(raw, "middle task") || strings.Contains(raw, "third task") || strings.Contains(raw, "external suffix after lost ACK") || c.Counts().NativeSends != 1 {
					t.Fatal("cold timeline not pinned")
				}
				return
			}
			selectRoute("a")
			peer.call("session.submit", req("return", "a", "third task"), &op)
			if mode == "both_full" {
				if op.State != "failed" || op.Reason != "handoff_budget" || a.Counts().Created != 1 || a.Counts().NativeSends != 1 {
					t.Fatal(op, a.Counts())
				}
			} else if op.State != "accepted" || a.Counts().Created != 2 || len(a.Dispatches()) != 2 || !strings.Contains(a.Dispatches()[1].Text, task) || strings.Count(a.Dispatches()[1].Text, "Historical reference only;") != 1 {
				t.Fatal("not a full fresh plan", op, a.Counts())
			}
			if _, peak := g.Counts(); peak != 1 {
				t.Fatal("concurrent writers", peak)
			}
		})
	}
}
