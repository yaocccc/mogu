//go:build linux

package daemon_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// Separate timeline reads from native receipt/terminal/live-branch evidence.
// The first projection sees an unreadable interval (as when Pi detects an
// append during its descriptor check). Hold its replacement across submit.
type settlementReader struct {
	*captureRouteFake
	reads        atomic.Int32
	release      chan struct{}
	stillMissing bool
}

func (d *settlementReader) ReadProjectedSpans(ctx context.Context, k driver.NativeKey, spans []driver.Span, _ session.SnapshotPreparation) ([]session.ProjectedSpan, error) {
	if d.reads.Add(1) == 1 {
		return nil, driver.ErrHistory
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-d.release:
	}
	if d.stillMissing {
		return nil, driver.ErrHistory
	}
	histories, err := d.ReadSpans(ctx, k, spans)
	if err != nil {
		return nil, err
	}
	out := make([]session.ProjectedSpan, len(histories))
	for i, h := range histories {
		p := &out[i]
		p.History = h
		for _, r := range h.Records {
			p.MessageCount++
			p.Items = append(p.Items, session.Item{ID: r.ID, Role: r.Role, Text: r.Text, MessageIndex: p.MessageCount})
			p.ItemEntries = append(p.ItemEntries, r.ID)
		}
	}
	return out, nil
}

func TestMultiBackendSettlementProjectionBarrier(t *testing.T) {
	for _, tc := range []struct {
		name, wantReason string
		missing, abort   bool
	}{{name: "readable"}, {name: "still_missing", missing: true, wantReason: "history_unavailable"}, {name: "abort_during_read", abort: true, wantReason: "dispatch_paused"}} {
		t.Run(tc.name, func(t *testing.T) {
			cwd := t.TempDir()
			mk := func(id string) *captureRouteFake {
				return &captureRouteFake{drivertest.New(drivertest.Config{Namespace: id, Models: []driver.Model{{Provider: "p", ID: id}}, PublicHistory: []string{"first", "answer"}, ContextBytes: 65536}), make(chan driver.Binding, 2)}
			}
			a := mk("a")
			b := &settlementReader{captureRouteFake: mk("b"), release: make(chan struct{}), stillMissing: tc.missing}
			reg, err := driver.NewRegistry(driver.Instance{ID: "a", Kind: "fake", Health: driver.Ready, Driver: a}, driver.Instance{ID: "b", Kind: "fake", Health: driver.Ready, Driver: b})
			if err != nil {
				t.Fatal(err)
			}
			f, _ := recoveryDaemon(t, daemon.Config{Token: "secret", Cwd: cwd, StateDir: cwd + "/state", Backends: reg, NoPlanUsage: true})
			release := sync.OnceFunc(func() { close(b.release) })
			defer release()
			w := recoveryPeer(t, f)
			e := edgeFixture{fixture: f, w: w}
			var pv proto.ModelsPreviewResult
			w.call("models.preview", proto.ModelsPreviewParams{Cwd: cwd}, &pv)
			routes := map[string]string{}
			for _, r := range pv.Routes {
				routes[r.BackendID] = r.RouteID
			}
			var o proto.SessionOpened
			w.call("session.new", map[string]string{"creationId": "settlement-new", "routeId": routes["a"], "cwd": cwd}, &o)
			h := o.Session.Session
			v := w.snapshot(h).Meta.SelectionVersion
			finish := func(d *captureRouteFake, x driver.Binding, op string) {
				t.Helper()
				turn := e.op(op).NativeReceipt
				if err := d.AppendAssistant(x.Source().Key, turn, op+"-answer", "answer"); err != nil {
					t.Fatal(err)
				}
				if err := d.Emit(x, driver.Event{Kind: driver.TurnEnded, TurnID: turn}); err != nil {
					t.Fatal(err)
				}
				e.await(t, op, "completed")
			}
			e.submit(h, routes["a"], "first", "first", v, "accepted")
			finish(a, <-a.opened, "first")
			v = e.pick(h, routes["b"], v)
			e.submit(h, routes["b"], "second", "second", v, "accepted")
			x := <-b.opened
			w.until(h, 2*time.Second, func(s proto.Snapshot) bool {
				return slices.ContainsFunc(s.Items, func(it view.Item) bool { return it.HistoryGap != "" })
			})
			finish(b.captureRouteFake, x, "second")
			// No snapshot, idle poll or wait for history between completed and submit.
			params := proto.SubmitParams{Session: h, RouteID: routes["b"], ExpectedSelectionVersion: &v, OperationID: "third", Text: "third", Intent: "next"}
			request := w.send("session.submit", params)
			// operations.get may overtake the actor; only inspect an admitted ID.
			var before proto.OperationStatus
			waitFor(t, 2*time.Second, "third registration", func() bool {
				er := w.wait(w.send("operations.get", proto.OperationRef{OperationID: "third"}), &before)
				if er != nil && er.Code != proto.CodeNotFound {
					t.Fatal(er)
				}
				return er == nil
			})
			if before.State != "registered" || before.NativeReceipt != "" || b.Counts().NativeSends != 1 {
				t.Fatalf("before history readback: %+v; sends=%d", before, b.Counts().NativeSends)
			}
			if tc.abort {
				w.fails(proto.CodeUnavailable, "session.abort", map[string]string{"session": h})
			}
			release()
			var got proto.OperationStatus
			if er := w.wait(request, &got); er != nil {
				t.Fatal(er)
			}
			wantFinal := "completed"
			if tc.wantReason != "" {
				wantFinal = "failed"
				if got.State != "failed" || got.Reason != tc.wantReason || got.NativeReceipt != "" || b.Counts().NativeSends != 1 {
					t.Fatal(got, b.Counts())
				}
			} else {
				if got.State != "accepted" || got.NativeReceipt == "" || b.Counts().NativeSends != 2 {
					t.Fatal(got, b.Counts())
				}
				finish(b.captureRouteFake, x, "third")
			}
			beforeReplay := b.Counts().NativeSends
			w.call("session.submit", params, &got)
			if b.Counts().NativeSends != beforeReplay || got.State != wantFinal {
				t.Fatal("replay", got, b.Counts())
			}
		})
	}
}

// The two native fixtures keep their own send journals. Run the Pi-origin
// rich journey without using transcript visibility as an admission barrier.
func TestMultiBackendSubmittedAfterCompleted(t *testing.T) {
	cfg := richJourneyConfig(t, "pi")
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	e := edgeFixture{fixture: f, w: w, cxHome: os.Getenv("CODEX_HOME")}
	var models proto.ModelsPreviewResult
	w.call("models.preview", proto.ModelsPreviewParams{Cwd: f.root}, &models)
	routes := map[string]string{}
	for _, r := range models.Routes {
		if r.Model == "fixture-model" || r.Model == "codex-fixture" {
			routes[r.BackendID] = r.RouteID
		}
	}
	var list proto.SessionsListResult
	waitFor(t, 5*time.Second, "imported native session", func() bool {
		w.call("sessions.list", proto.SessionsListParams{}, &list)
		return len(list.Sessions) == 1
	})
	var opened proto.SessionOpened
	w.call("session.open", proto.SessionOpenParams{LogicalID: list.Sessions[0].LogicalID}, &opened)
	h := opened.Session.Session
	dest := "pi"
	v := e.pick(h, routes[dest], w.snapshot(h).Meta.SelectionVersion)
	for n := 2; n <= 18; n++ {
		if n == 11 || n == 16 {
			if n == 11 {
				dest = "cx"
			} else {
				dest = "pi"
			}
			v = e.pick(h, routes[dest], v)
		}
		if n == 12 {
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command"}})
		}
		id := fmt.Sprintf("immediate-%02d", n)
		e.submit(h, routes[dest], id, id, v, "accepted")
		if n == 12 {
			s := w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 })
			edgeAnswer(w, h, s.Meta.Dialogs[0])
		}
		e.await(t, id, "completed")
		if n == 12 {
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{})
		}
	}
	_, pis := e.piCalls(t)
	if len(pis) != 12 || e.cxCount(t, "turn/start") != 5 {
		t.Fatalf("unexpected writes: Pi %d Codex %d", len(pis), e.cxCount(t, "turn/start"))
	}
	w.until(h, 4*time.Second, func(s proto.Snapshot) bool {
		var users []string
		for _, it := range s.Items {
			if it.HistoryGap != "" {
				return false
			}
			if it.Role == "user" {
				users = append(users, it.Text)
			}
		}
		if len(users) != 18 {
			return false
		}
		for i := 1; i < 18; i++ {
			if users[i] != fmt.Sprintf("immediate-%02d", i+1) {
				return false
			}
		}
		return s.Items[len(s.Items)-1].Role == "assistant"
	})
}
