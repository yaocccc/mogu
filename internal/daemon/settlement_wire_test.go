//go:build linux

package daemon_test

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Hold the authoritative history read for the next handoff. A completed
// receipt is neither a history proof nor permission to resend an operation.
type settlementReader struct {
	*captureRouteFake
	entered, release chan struct{}
	stillMissing     bool
}

type settlementBinding struct {
	driver.Binding
	driver.LiveCatalog
	reader *settlementReader
}

func (d *settlementReader) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := d.captureRouteFake.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	return &settlementBinding{b, b.(driver.LiveCatalog), d}, nil
}

func (b *settlementBinding) ConfirmIdle(ctx context.Context) (bool, error) {
	return b.Binding.(interface {
		ConfirmIdle(context.Context) (bool, error)
	}).ConfirmIdle(ctx)
}

func (b *settlementBinding) ReadLiveHistory(ctx context.Context, after string) (driver.History, error) {
	select {
	case b.reader.entered <- struct{}{}:
	case <-ctx.Done():
		return driver.History{}, ctx.Err()
	}
	select {
	case <-ctx.Done():
		return driver.History{}, ctx.Err()
	case <-b.reader.release:
	}
	if b.reader.stillMissing {
		return driver.History{}, driver.ErrHistory
	}
	return b.Binding.(driver.LiveHistoryReader).ReadLiveHistory(ctx, after)
}

func TestMultiBackendSettlementProjectionBarrier(t *testing.T) {
	for _, tc := range []struct {
		name, wantReason string
		missing, abort   bool
	}{{name: "readable"}, {name: "still_missing", missing: true, wantReason: "handoff_unverified"}, {name: "abort_during_read", abort: true, wantReason: "handoff_unverified"}} {
		t.Run(tc.name, func(t *testing.T) {
			cwd := t.TempDir()
			mk := transferFakes([]string{"first", "answer"}, nil, 2)
			a := mk("a")
			b := &settlementReader{captureRouteFake: mk("b"), entered: make(chan struct{}, 1), release: make(chan struct{}), stillMissing: tc.missing}
			f, _ := recoveryDaemon(t, fakeTransferConfig(t, cwd, a, b))
			release := sync.OnceFunc(func() { close(b.release) })
			defer release()
			w := recoveryPeer(t, f)
			e := edgeFixture{fixture: f, w: w}
			routes := w.routesByBackend(cwd)
			o := callResult[proto.SessionOpened](w, "session.new", map[string]string{"creationId": "settlement-new", "routeId": routes["a"], "cwd": cwd})
			h := o.Session.Session
			v := w.snapshot(h).Meta.SelectionVersion
			finish := func(d *captureRouteFake, x driver.Binding, op string) {
				t.Helper()
				turn := e.op(op).NativeReceipt
				require.NoError(t, d.AppendAssistant(x.Source().Key, turn, op+"-answer", "answer"))
				require.NoError(t, d.Emit(x, driver.Event{Kind: driver.TurnEnded, TurnID: turn}))
				e.await(t, op, "completed")
			}
			e.submit(h, routes["a"], "first", "first", v, "accepted")
			finish(a, <-a.opened, "first")
			v = e.pick(h, routes["b"], v)
			e.submit(h, routes["b"], "second", "second", v, "accepted")
			x := <-b.opened
			target := e.handoffTarget(t, o.Session.LogicalID, "second")
			h = target.Session
			v = e.pick(h, routes["a"], target.SelectionVersion)
			finish(b.captureRouteFake, x, "second")
			// No snapshot, idle poll or wait for history between completed and submit.
			params := proto.SubmitParams{Session: h, RouteID: routes["a"], ExpectedSelectionVersion: &v, OperationID: "third", Text: "third", Intent: "next"}
			request := w.send("session.submit", params)
			waitRouteSignal(t, b.entered, 2*time.Second, "third handoff did not read native history")
			before := e.op("third")
			if before.State != "registered" || before.NativeReceipt != "" || a.Counts().NativeSends != 1 || b.Counts().NativeSends != 1 {
				t.Fatalf("before history readback: %+v; sends=%d", before, b.Counts().NativeSends)
			}
			if tc.abort {
				w.fails(proto.CodeUnavailable, "session.abort", map[string]string{"session": h})
			}
			release()
			var got proto.OperationStatus
			w.mustWait(request, &got)
			wantFinal := "completed"
			if tc.wantReason != "" {
				wantFinal = "failed"
				if got.State != "failed" || got.Reason != tc.wantReason || got.NativeReceipt != "" || a.Counts().NativeSends != 1 || b.Counts().NativeSends != 1 {
					t.Fatal(got, b.Counts())
				}
			} else {
				if got.State != "accepted" || got.NativeReceipt == "" || got.TargetLogicalID == "" || b.Counts().NativeSends != 1 || a.Counts().NativeSends != 2 {
					t.Fatal(got, b.Counts())
				}
				finish(a, <-a.opened, "third")
			}
			beforeReplay := a.Counts().NativeSends
			w.call("session.submit", params, &got)
			if a.Counts().NativeSends != beforeReplay || b.Counts().NativeSends != 1 || got.State != wantFinal {
				t.Fatal("replay", got, b.Counts())
			}
		})
	}
}

// Submit again immediately after completion without polling the history.
func TestMultiBackendSubmittedAfterCompleted(t *testing.T) {
	e, routes, _, opened := openJourney(t, richJourneyConfig(t, "pi"))
	w := e.w
	h := opened.Session.Session
	dest, other := "pi", "cx"
	ids := []string{opened.Session.LogicalID}
	v := e.pick(h, routes[dest], w.snapshot(h).Meta.SelectionVersion)
	for n := 2; n <= 18; n++ {
		if n == 11 || n == 16 {
			dest, other = other, dest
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
		op := e.await(t, id, "completed")
		if n == 11 || n == 16 {
			require.That(t, op.TargetLogicalID != "" && !slices.Contains(ids, op.TargetLogicalID), op)
			ids = append(ids, op.TargetLogicalID)
			o := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: op.TargetLogicalID})
			h, v = o.Session.Session, o.Session.SelectionVersion
		} else {
			require.That(t, op.TargetLogicalID == "", op)
		}
		if n == 12 {
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{})
		}
	}
	_, pis := e.piCalls(t)
	if len(pis) != 12 || e.cxCount(t, "turn/start") != 5 {
		t.Fatalf("unexpected writes: Pi %d Codex %d", len(pis), e.cxCount(t, "turn/start"))
	}
	for i, bounds := range [][2]int{{1, 10}, {11, 15}, {16, 18}} {
		m := coldEdge(t, e, ids[i])
		w.until(m.Session, 4*time.Second, func(s proto.Snapshot) bool {
			users := journeyUsers(s)
			if len(users) != bounds[1]-bounds[0]+1 {
				return false
			}
			for j, text := range users {
				n := bounds[0] + j
				if n == 1 {
					if text != "turn 01 [image1]" {
						return false
					}
					continue
				}
				want := fmt.Sprintf("immediate-%02d", n)
				if j == 0 {
					if !strings.HasPrefix(text, "# Conversation Handoff") || !strings.HasSuffix(text, want) {
						return false
					}
				} else if text != want {
					return false
				}
			}
			return s.Items[len(s.Items)-1].Role == "assistant"
		})
	}
}
