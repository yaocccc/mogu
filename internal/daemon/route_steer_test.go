package daemon

import (
	"database/sql"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestBusySubmitSkipsDeferredDiscovery(t *testing.T) {
	f := newAdmissionFixture(t)
	f.finish(f.start(f.p1, f.input("root")), "accepted")
	// A live picker refresh can evict a row even while its turn is active.
	f.h.routes.catalog, f.h.routes.catalogWriter = nil, nil
	v := f.input("injection")
	require.That(t, !f.h.deferRouteLookup(f.p2, sessionCall{submit: &v}), "busy input deferred to a later turn")
	f.finish(f.start(f.p2, v), "accepted")
	sends := f.d.Dispatches()
	require.That(t, len(sends) == 2 && sends[1].Intent == "steer" && sends[1].Model == sends[0].Model && f.d.models.Load() == 1, sends)
}

type turnCursors []string

func (c turnCursors) UserCursors(string) []string { return c }

func TestTurnUserOwnership(t *testing.T) {
	u := turnUsers{turn: "run", ops: []string{"first"}}
	u.refresh(turnCursors{"one"}, "other", false)
	require.That(t, len(u.byID) == 0)
	u.refresh(turnCursors{"one"}, "run", false)
	u.refresh(turnCursors{"one"}, "run", false)
	require.That(t, len(u.byID) == 1 && u.byID["one"] == "first")
	// A native user already visible before dispatch cannot belong to this
	// steer, even if the row count would otherwise match after its ACK.
	foreign := turnCursors{"one", "extra"}
	u.dispatch(foreign, catalog.Operation{Intent: "steer", ID: "second"}, 1)
	u.ops = append(u.ops, "second")
	u.refresh(foreign, "run", true)
	require.That(t, len(u.byID) == 1 && u.byID["one"] == "first")
	u.dispatch(foreign, catalog.Operation{Intent: "next", ID: "third"}, 2)
	require.That(t, len(u.byID) == 0 && u.initial == "third")
}

func TestTurnUserMissingLivePrefix(t *testing.T) {
	u := turnUsers{turn: "run", ops: []string{"first"}}
	u.dispatch(turnCursors{}, catalog.Operation{Intent: "steer", ID: "second"}, 0)
	// The first notification is missing. The next user appears before its ACK.
	u.refresh(turnCursors{"two"}, "run", false)
	require.That(t, len(u.byID) == 0, "second user borrowed the first operation", u.byID)
	u.ops = append(u.ops, "second")
	u.refresh(turnCursors{"two", "one"}, "run", false)
	require.That(t, len(u.byID) == 0, "late notification order is not native order", u.byID)
	u.refresh(turnCursors{"one", "two"}, "run", true)
	require.That(t, u.byID["one"] == "first" && u.byID["two"] == "second", u.byID)
}

func parkDelegateWake(t *testing.T, h *handle, v proto.SubmitParams) chan struct{} {
	t.Helper()
	p := h.s.localPeer(t.Context(), h.logicalID)
	h.routeRequest(p, sessionCall{Frame: proto.Frame{Method: proto.MethodSessionSubmit}, submit: &v, wakeAfter: time.Now().UnixNano()})
	require.That(t, len(p.local) == 1, "wake not parked synchronously")
	result, err := p.awaitLocal()
	require.NoError(t, err)
	_, err = h.s.index.Operation(t.Context(), v.OperationID)
	require.That(t, errors.Is(err, sql.ErrNoRows), "wake registered before admission", err)
	ready, ok := result.(chan struct{})
	require.That(t, ok && ready != nil && ready == h.routes.wakeReady, result)
	h.publish()
	select {
	case <-ready:
		t.Fatal("wake released before admission")
	default:
	}
	return ready
}

func TestAmbiguousSteerRequiresIdleBeforeNextWrite(t *testing.T) {
	f := newAdmissionFixture(t)
	f.finish(f.start(f.p1, f.input("root")), "accepted")
	f.d.Plan("lost", drivertest.Script{AfterAccept: drivertest.Gate{Err: errors.New("lost receipt")}})
	lost := f.finish(f.start(f.p1, f.input("lost")), "unknown")
	require.That(t, errors.Is(f.rejected(f.input("blocked")), driver.ErrBusy))
	require.That(t, f.d.Counts().NativeSends == 2, f.d.Counts())
	v := f.input("fresh")
	ready := parkDelegateWake(t, f.h, v)
	require.That(t, f.d.Counts().NativeSends == 2 && f.h.routes.sending == nil)
	f.settle("root")
	select {
	case <-ready:
	default:
		t.Fatal("idle check blocked after root settlement")
	}
	p := f.h.s.localPeer(t.Context(), f.h.logicalID)
	f.h.routeRequest(p, sessionCall{Frame: proto.Frame{Method: proto.MethodSessionSubmit}, submit: &v, wakeAfter: time.Now().UnixNano()})
	for len(p.local) == 0 {
		nextCodexPost(t, f.h)()
	}
	result, err := p.awaitLocal()
	require.NoError(t, err)
	require.That(t, result.(proto.OperationStatus).State == "accepted" && !f.h.routes.verifyIdle, result)
	require.That(t, f.d.Counts().NativeSends == 3 && statusOf(f.operation("lost")) == lost)
}

func TestDirectSteerSharesTurnAndReceipt(t *testing.T) {
	for _, unkeyed := range []bool{false, true} {
		name := "keyed"
		if unkeyed {
			name = "unkeyed"
		}
		t.Run(name, func(t *testing.T) {
			f := newConfiguredAdmissionFixture(t, driver.Capabilities{Steer: true, RequireVerifiedSettings: true}, unkeyed)
			h := f.h
			w := h.routes.writer
			root := f.finish(f.start(f.p1, f.input("root")), "accepted")
			require.That(t, (root.NativeReceipt == "") == unkeyed && f.d.checks.Load() == 1 && f.d.models.Load() == 1, root)
			v := f.input("steer")
			v.Speed = "fast"
			h.subs[f.p1] = &transcriptWindow{}
			reply := f.start(f.p1, v)
			require.That(t, !reply.done && h.routes.sending != nil && h.routes.sending.dispatch == dispatchAwaitReceipt && f.operation("steer").State == "send_attempting", reply)
			f.p1.cancel()
			h.removeSubscriber(f.p1)
			require.That(t, errors.Is(f.rejected(f.input("overlap")), driver.ErrBusy))
			got := f.finish(reply, "accepted")
			ops := h.routes.turns[root.NativeReceipt]
			require.That(t, len(h.routes.turns) == 1 && len(ops) == 2 && ops[0].ID == "root" && ops[1].ID == "steer", ops)
			require.That(t, got.NativeReceipt == root.NativeReceipt && h.routes.writer == w && h.routes.epoch == 1, got, root)
			sends := f.d.Dispatches()
			require.That(t, len(sends) == 2 && sends[0].Intent == "next" && sends[0].Speed == "normal" && sends[0].ConfirmSettings != nil, sends)
			require.That(t, sends[1].Intent == "steer" && sends[1].OperationID == "steer" && sends[1].Text == v.Text &&
				sends[1].Speed == "" && sends[1].ConfirmSettings == nil, sends[1])
			route, thinking, err := h.s.index.AppliedSettings(t.Context(), h.logicalID, h.nativeRef.Key)
			require.NoError(t, err)
			require.That(t, route == v.RouteID && thinking == v.Thinking, route, thinking)
			require.That(t, f.d.Counts().AcceptedTurns == 1 && f.d.Counts().Opened == 1 && f.d.models.Load() == 1 && f.d.checks.Load() == 1, f.d.Counts())
			require.That(t, f.finish(f.start(f.p2, v), "accepted") == got)
			if unkeyed {
				h.finishRouteOps("", driver.TurnCompleted)
				require.That(t, f.operation("root").State == "completed")
				op := f.operation("steer")
				require.That(t, op.State == "accepted" && op.Reason == "terminal_unknown", "unkeyed start borrowed the previous outcome", op)
				return
			}
			f.settle("root")
			completed := f.operation("steer")
			require.That(t, completed.State == "completed" && completed.Receipt == root.NativeReceipt && completed.Intent == "steer", completed)
			require.That(t, f.finish(f.start(f.p2, v), "completed") == statusOf(completed))
			v.Text = "mutated payload"
			conflict := f.start(f.p2, v)
			require.That(t, conflict.done && errors.Is(conflict.err, catalog.ErrConflict) && f.d.Counts().NativeSends == 2, conflict, f.d.Counts())
		})
	}
}

func TestSteerAcceptanceDebtOnExit(t *testing.T) {
	f := newAdmissionFixture(t)
	root := f.finish(f.start(f.p1, f.input("root")), "accepted")
	h := f.h
	// Both the steer's initial ACK write and its first retry at EOF fail.
	for range 2 {
		InstallReviewFault(h.s, "steer", "accepted")
	}
	reply := f.start(f.p2, f.input("steer"))
	for !reply.done {
		nextCodexPost(t, h)()
	}
	require.That(t, reply.err != nil && f.operation("steer").State == "send_attempting")
	require.NoError(t, h.routes.writer.Close())
	for h.routes.writer != nil {
		nextCodexPost(t, h)()
	}
	d := h.routes.acceptedDebt
	require.That(t, d != nil && d.mode == lostReceipt && d.retryChan() != nil && !h.routes.inFlight(), "live turn after EOF", h.routes.turns)
	h.retryAccepted()
	for _, id := range []string{"root", "steer"} {
		op := f.operation(id)
		require.That(t, op.State == "accepted" && op.Reason == "terminal_unknown" && op.Receipt == root.NativeReceipt, op)
	}
	require.That(t, !h.routes.hasDebt() && !h.routes.inFlight() && f.d.Counts().NativeSends == 2 && f.d.Counts().AcceptedTurns == 1, f.d.Counts())
}

// Losing the target before the write must not start a fresh turn. After
// acceptance, even an end that overtakes the steer ACK covers both inputs.
func TestDirectSteerCompletionRace(t *testing.T) {
	for _, stage := range []string{"before_write", "before_ack"} {
		t.Run(stage, func(t *testing.T) {
			f := newAdmissionFixture(t)
			f.finish(f.start(f.p1, f.input("root")), "accepted")
			entered, release := make(chan struct{}), make(chan struct{})
			gate := drivertest.Gate{Entered: entered, Release: release}
			script := drivertest.Script{BeforeWrite: gate}
			state, sends := "failed", 1
			if stage == "before_ack" {
				script = drivertest.Script{AfterAccept: gate}
				state, sends = "completed", 2
			}
			f.d.Plan("steer", script)
			v := f.input("steer")
			reply := f.start(f.p2, v)
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("steer did not reach native gate")
			}
			f.settle("root")
			require.That(t, !reply.done && f.operation("steer").State == "send_attempting")
			require.That(t, errors.Is(f.rejected(f.input("overlap")), driver.ErrBusy))
			close(release)
			got := f.finish(reply, state)
			require.That(t, f.finish(f.start(f.p1, v), state) == got && !f.h.routes.inFlight(), got)
			require.That(t, f.d.Counts().NativeSends == sends && f.d.Counts().AcceptedTurns == 1 && f.d.models.Load() == 1, f.d.Counts())
		})
	}
}

func TestDirectActiveAdmission(t *testing.T) {
	for _, mode := range []string{"unsupported", "route", "thinking", "stopping", "dialog", "settling", "multiple_turns"} {
		t.Run(mode, func(t *testing.T) {
			f := newConfiguredAdmissionFixture(t, driver.Capabilities{Steer: mode != "unsupported"}, false)
			f.finish(f.start(f.p1, f.input("root")), "accepted")
			r := &f.h.routes
			v := f.input("overlap")
			switch mode {
			case "route":
				v.RouteID = f.routes["model-b"].RouteID
			case "thinking":
				v.Thinking = "high"
			case "stopping":
				r.stopping = true
			case "dialog":
				f.h.interaction.dialogs = map[string]*routeDialog{"waiting": {writer: r.writer}}
			case "settling":
				r.settle = &routeSettlement{w: r.writer, epoch: r.epoch, operation: "root"}
			case "multiple_turns":
				r.turns["other"] = []catalog.Operation{{ID: "second"}}
			}
			err := f.rejected(v)
			if mode == "route" || mode == "thinking" {
				require.That(t, wireErr(err).Reason == "active_route_mismatch", err)
			} else {
				require.That(t, errors.Is(err, driver.ErrBusy), err)
			}
			require.That(t, r.sending == nil && f.d.Counts().NativeSends == 1 && f.d.models.Load() == 1 && f.d.checks.Load() == 1, f.d.Counts())
		})
	}
}

func TestDirectIdleSettings(t *testing.T) {
	f := newAdmissionFixture(t)
	for i, want := range []struct{ model, thinking, speed string }{
		{"model-a", "low", "normal"},
		{"model-b", "high", "fast"},
		{"model-c", "medium", "ultrafast"},
		{"model-a", "low", "normal"},
	} {
		v := proto.SubmitParams{OperationID: "turn-" + strconv.Itoa(i), RouteID: f.routes[want.model].RouteID, Thinking: want.thinking, Speed: want.speed, Text: "next turn"}
		if i > 0 {
			require.That(t, wireErr(f.rejected(v)).Reason == "active_route_mismatch")
			f.settle(f.d.Dispatches()[i-1].OperationID)
			require.That(t, f.d.Counts().NativeSends == i, f.d.Counts())
		}
		f.finish(f.start(f.p2, v), "accepted")
		got := f.d.Dispatches()[i]
		require.That(t, got.OperationID == v.OperationID && got.Intent == "next" && got.Model == want.model && got.Thinking == want.thinking && got.Speed == want.speed, got, want)
	}
	require.That(t, f.d.Counts().AcceptedTurns == 4 && f.d.models.Load() == 4 && f.d.checks.Load() == 4, f.d.Counts())
}
