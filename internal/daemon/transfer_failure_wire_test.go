//go:build linux

package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
)

type withheldInput struct{ *captureRouteFake }

func (f withheldInput) ReadAcceptedInput(context.Context, driver.NativeKey, driver.Receipt) (driver.History, driver.Record, error) {
	return driver.History{}, driver.Record{}, driver.ErrHistory
}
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
			reg, e := driver.NewRegistry(driver.Instance{ID: "a", Kind: "fake", Driver: source, Health: driver.Ready}, driver.Instance{ID: "b", Kind: "fake", Driver: target, Health: driver.Ready})
			if e != nil {
				t.Fatal(e)
			}
			cfg := daemon.Config{Token: "secret", Backends: reg, Cwd: cwd, StateDir: cwd + "/state", NoPlanUsage: true}
			s, e := daemon.New(cfg)
			if e != nil {
				t.Fatal(e)
			}
			defer func() {
				if s != nil {
					_ = s.Close()
				}
			}()
			srv := httptest.NewServer(s.LocalHandler())
			defer srv.Close()
			f := fixture{s: s, url: "ws" + strings.TrimPrefix(srv.URL, "http") + proto.WSPath}
			w := f.connect(t)
			defer w.c.CloseNow()
			w.call("client.enableFeatures", proto.ClientFeatures{Features: []string{"logicalSessionsV1", "modelRoutesV1"}}, nil)
			var list proto.ModelsPreviewResult
			w.call("models.preview", map[string]string{"cwd": cwd}, &list)
			rs := map[string]string{}
			for _, r := range list.Routes {
				rs[r.BackendID] = r.RouteID
			}
			var open proto.SessionOpened
			w.call("session.new", map[string]string{"creationId": "create", "cwd": cwd, "routeId": rs["a"]}, &open)
			h := open.Session.Session
			meta := w.snapshot(h).Meta
			var op proto.OperationStatus
			req := map[string]any{"session": h, "operationId": "prior", "intent": "next", "text": "prior", "routeId": rs["a"], "expectedSelectionVersion": meta.SelectionVersion}
			w.call("session.submit", req, &op)
			src := <-a.opened
			if mode == "queued" {
				turn := op.NativeReceipt
				var p proto.SelectionResult
				w.call("session.selectRoute", map[string]any{"session": h, "routeId": rs["b"], "expectedSelectionVersion": meta.SelectionVersion}, &p)
				req["routeId"], req["operationId"], req["text"], req["expectedSelectionVersion"] = rs["b"], "frozen", "next", p.SelectionVersion
				w.call("session.submit", req, &op)
				if op.State != "queued" || b.Counts().Opened != 0 {
					t.Fatal(op)
				}
				w.call("session.selectRoute", map[string]any{"session": h, "routeId": rs["a"], "expectedSelectionVersion": p.SelectionVersion}, &p)
				if e := a.AppendAssistant(src.Source().Key, turn, "late", "finished after enqueue"); e != nil {
					t.Fatal(e)
				}
				if e := a.Emit(src, driver.Event{Kind: driver.TurnEnded, TurnID: turn}); e != nil {
					t.Fatal(e)
				}
				waitFor(t, 2*time.Second, "frozen transfer", func() bool {
					w.call("operations.get", map[string]string{"operationId": "frozen"}, &op)
					return op.State == "accepted"
				})
				calls := b.Dispatches()
				if len(calls) != 1 || !strings.Contains(calls[0].Text, "finished after enqueue") || !strings.HasSuffix(calls[0].Text, "next") || w.snapshot(h).Meta.SelectedRoute != rs["a"] {
					t.Fatal("wrong frozen route, source tail or selected route")
				}
				return
			}
			if e := a.Emit(src, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}); e != nil {
				t.Fatal(e)
			}
			waitFor(t, time.Second, "source complete", func() bool {
				w.call("operations.get", map[string]string{"operationId": "prior"}, &op)
				return op.State == "completed"
			})
			var pick proto.SelectionResult
			w.call("session.selectRoute", map[string]any{"session": h, "expectedSelectionVersion": meta.SelectionVersion, "routeId": rs["b"]}, &pick)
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
				if b.Counts().Opened != 0 {
					t.Fatal("opened target before Close finished")
				}
				slow.unblock()
				if err := w.wait(id, &op); err != nil {
					t.Fatal(err)
				}
			} else {
				w.call("session.submit", req, &op)
			}
			if op.State != want {
				t.Fatal(op)
			}
			before := b.Counts()
			index, e := catalog.Open(cfg.StateDir)
			if e != nil {
				t.Fatal(e)
			}
			segs, e := index.Segments(t.Context(), meta.LogicalID)
			if ce := index.Close(); ce != nil {
				t.Fatal(ce)
			}
			wantSegments := 1
			if mode == "unverified" {
				wantSegments = 2
			}
			if e != nil || len(segs) != wantSegments {
				t.Fatal("unaccepted operation published a segment", mode, segs, e)
			}
			w.call("session.submit", req, &op)
			if b.Counts().NativeSends != before.NativeSends {
				t.Fatal("replay wrote twice")
			}
			switch mode {
			case "missing_source", "budget":
				if before.Opened != 0 || a.Counts().Writers != 1 {
					t.Fatal(a.Counts(), before)
				}
			case "negative_receipt":
				if before.AcceptedTurns != 0 {
					t.Fatal(before)
				}
				req["operationId"] = "new-switch"
				w.call("session.submit", req, &op)
				after := b.Counts()
				if op.State != "accepted" || after.Created != before.Created || after.Opened != before.Opened+1 || after.NativeSends != before.NativeSends+1 {
					t.Fatal("retry must reacquire same target exactly once", op, before, after)
				}
			case "lost_ack", "unverified":
				if before.AcceptedTurns != 1 {
					t.Fatal(before)
				}
				if mode == "unverified" {
					binding := <-b.opened
					if e := b.Emit(binding, driver.Event{Kind: driver.MessageUpdated, TurnID: op.NativeReceipt, ItemID: "late", Text: b.Dispatches()[0].Text}); e != nil {
						t.Fatal(e)
					}
					if e := b.Emit(binding, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}); e != nil {
						t.Fatal(e)
					}
					waitFor(t, time.Second, "terminal without verification", func() bool {
						w.call("operations.get", map[string]string{"operationId": "switch"}, &op)
						return op.State == "completed"
					})
					want = "completed"
					events, _ := json.Marshal(w.events)
					if strings.Contains(string(events), "Historical reference only;") {
						t.Fatal("unverified prefix in streamed events")
					}
					w.call("session.open", map[string]string{"logicalId": meta.LogicalID}, &open)
					snap := w.snapshot(h)
					raw, _ := json.Marshal(snap)
					if strings.Contains(string(raw), "Historical reference only;") || !strings.Contains(string(raw), "handoff_unverified") {
						t.Fatal("unsafe or misleading timeline")
					}
				}
				w.fails(proto.CodeUnavailable, "session.resumePending", map[string]string{"session": h})
				_ = w.c.CloseNow()
				if e = s.Close(); e != nil {
					t.Fatal(e)
				}
				s = nil
				s, e = daemon.New(cfg)
				if e != nil {
					t.Fatal(e)
				}
				next := httptest.NewServer(s.LocalHandler())
				defer next.Close()
				f.s = s
				f.url = "ws" + strings.TrimPrefix(next.URL, "http") + proto.WSPath
				peer := f.connect(t)
				defer peer.c.CloseNow()
				peer.call("client.enableFeatures", proto.ClientFeatures{Features: []string{"logicalSessionsV1", "modelRoutesV1"}}, nil)
				peer.call("session.open", map[string]string{"logicalId": meta.LogicalID}, &open)
				req["session"] = open.Session.Session
				peer.call("session.submit", req, &op)
				cold := peer.snapshot(open.Session.Session)
				raw, _ := json.Marshal(cold)
				if strings.Contains(string(raw), "Historical reference only;") || len(cold.Items) == 0 || cold.Items[0].Text != "prior" || op.State != want || b.Counts().NativeSends != 1 || b.Counts().Writers != 0 {
					t.Fatal("recovery replayed or disclosed uncertain target", op, b.Counts())
				}
				if mode == "lost_ack" {
					req["operationId"] = "do-not-retry"
					peer.fails(proto.CodeUnavailable, "session.submit", req)
					if b.Counts().NativeSends != 1 || b.Counts().Writers != 0 {
						t.Fatal("unknown delivery granted another send")
					}
				}
			}
		})
	}
}
