//go:build linux

package daemon_test

import (
	"context"
	"fmt"
	"os"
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
	t.Parallel()
	for _, tc := range []struct {
		name, wantReason string
		missing, mutated bool
	}{{name: "readable"}, {name: "still_missing", missing: true, wantReason: proto.HandoffUnverified}, {name: "mutated_during_read", mutated: true, wantReason: proto.HandoffUnverified}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cwd := t.TempDir()
			mk := transferFakes([]string{"first", "answer", "concurrent"}, nil, 2)
			a := mk("a")
			b := &settlementReader{captureRouteFake: mk("b"), entered: make(chan struct{}, 1), release: make(chan struct{}), stillMissing: tc.missing}
			f, _ := recoveryDaemon(t, fakeTransferConfig(t, cwd, a, b))
			release := sync.OnceFunc(func() { close(b.release) })
			defer release()
			w := recoveryPeer(t, f)
			e := edgeFixture{fixture: f, w: w}
			routes := w.routesByBackend(cwd)
			o := callResult[proto.SessionOpened](w, "session.new", map[string]string{"creationId": "settlement-new", "routeId": routes["b"], "cwd": cwd})
			h := o.Session.Session
			w.snapshot(h)
			finish := func(d *captureRouteFake, x driver.Binding, op string) {
				t.Helper()
				turn := e.op(op).NativeReceipt
				require.NoError(t, d.AppendAssistant(x.Source().Key, turn, op+"-answer", "answer"))
				require.NoError(t, d.Emit(x, driver.Event{Kind: driver.TurnEnded, TurnID: turn, Outcome: driver.TurnCompleted}))
				e.await(t, op, "completed")
			}
			e.submit(h, routes["b"], "first", "first", "accepted")
			x := <-b.opened
			finish(b.captureRouteFake, x, "first")
			// No snapshot, idle poll or wait for history between completed and handoff.
			params := proto.SessionHandoffParams{Session: h, TargetBackend: "a"}
			request := w.send(proto.MethodSessionHandoff, params)
			waitRouteSignal(t, b.entered, 2*time.Second, "handoff did not read native history")
			require.That(t, a.Counts().Opened == 0 && a.Counts().NativeSends == 0 && b.Counts().NativeSends == 1, a.Counts(), b.Counts())
			if tc.mutated {
				e.submit(h, routes["b"], "concurrent", "concurrent", "accepted")
			}
			release()
			var draft proto.SessionHandoffResult
			err := w.wait(request, &draft)
			if tc.wantReason != "" {
				require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == tc.wantReason && a.Counts().Opened == 0 && a.Counts().NativeSends == 0, err, a.Counts())
			} else {
				require.That(t, err == nil && draft.TargetBackend == "a" && strings.Contains(draft.Text, "first") && strings.Contains(draft.Text, "answer") && a.Counts().Opened == 0 && a.Counts().NativeSends == 0, draft, err, a.Counts())
			}
		})
	}
}

// Submit again immediately after completion without polling the history.
func TestMultiBackendSubmittedAfterCompleted(t *testing.T) {
	t.Parallel()
	e, routes, _, opened := openJourney(t, richJourneyConfig(t, "pi"))
	w := e.w
	h := opened.Session.Session
	dest, other := "pi", "cx"
	ids := []string{opened.Session.LogicalID}
	w.snapshot(h)
	totalTurns, handoffOut, toolAt, handoffBack := 7, 3, 4, 6
	if os.Getenv("MOGU_STRESS") == "1" {
		totalTurns, handoffOut, toolAt, handoffBack = 18, 11, 12, 16
	}
	for n := 2; n <= totalTurns; n++ {
		id := fmt.Sprintf("immediate-%02d", n)
		body := id
		if n == handoffOut || n == handoffBack {
			dest, other = other, dest
			draft := callResult[proto.SessionHandoffResult](w, proto.MethodSessionHandoff, proto.SessionHandoffParams{
				Session: h, TargetBackend: dest,
			})
			o := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
				CreationID: fmt.Sprintf("immediate-handoff-%d", n), RouteID: routes[dest], Cwd: draft.Cwd,
			})
			require.That(t, !slices.Contains(ids, o.Session.LogicalID), o.Session)
			ids = append(ids, o.Session.LogicalID)
			h = o.Session.Session
			body = draft.Text + id
		}
		if n == toolAt {
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command"}})
		}
		e.submit(h, routes[dest], id, body, "accepted")
		if n == toolAt {
			s := w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 })
			edgeAnswer(w, h, s.Meta.Dialogs[0])
		}
		op := e.await(t, id, "completed")
		require.That(t, op.LogicalID == ids[len(ids)-1], op)
		if n == toolAt {
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{})
		}
	}
	_, pis := e.piCalls(t)
	wantCx := handoffBack - handoffOut
	wantPi := (totalTurns - 1) - wantCx
	if len(pis) != wantPi || e.cxCount(t, "turn/start") != wantCx {
		t.Fatalf("unexpected writes: Pi %d Codex %d", len(pis), e.cxCount(t, "turn/start"))
	}
	for i, bounds := range [][2]int{{1, handoffOut - 1}, {handoffOut, handoffBack - 1}, {handoffBack, totalTurns}} {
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
