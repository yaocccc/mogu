package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// The independent responder observes every attempted answer, including
// cancellation and uncertain writes. It doesn't deduplicate for the actor.
type dialogBackend struct {
	*drivertest.Fake
	opened  chan *dialogWriter
	answers chan driver.Answer
	results chan error
}
type dialogWriter struct {
	driver.Binding
	backend *dialogBackend
}

func (f *dialogBackend) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := f.Fake.Open(ctx, req)
	if err != nil {
		return b, err
	}
	w := &dialogWriter{b, f}
	f.opened <- w
	return w, nil
}
func (w *dialogWriter) LiveModels(ctx context.Context) ([]driver.RouteModel, error) {
	return w.Binding.(driver.LiveCatalog).LiveModels(ctx)
}
func (w *dialogWriter) ConfirmIdle(ctx context.Context) (bool, error) {
	return w.Binding.(interface {
		ConfirmIdle(context.Context) (bool, error)
	}).ConfirmIdle(ctx)
}
func (w *dialogWriter) ReadLiveHistory(ctx context.Context, after string) (driver.History, error) {
	return w.Binding.(driver.LiveHistoryReader).ReadLiveHistory(ctx, after)
}
func (w *dialogWriter) Answer(ctx context.Context, a driver.Answer) error {
	select {
	case w.backend.answers <- a:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-w.backend.results:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (w *wire) singleRouteDialog(h string, timeout time.Duration) proto.Dialog {
	w.t.Helper()
	return w.until(h, timeout, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta.Dialogs[0]
}

func waitRouteSignal(t *testing.T, ch <-chan struct{}, timeout time.Duration, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(timeout):
		t.Fatal(what)
	}
}

func (f *dialogBackend) takeAnswer(t *testing.T, details ...any) driver.Answer {
	t.Helper()
	select {
	case a := <-f.answers:
		return a
	case <-time.After(2 * time.Second):
		t.Fatal(details...)
	}
	return driver.Answer{}
}

func newDialogBackendKind(id, kind string) *dialogBackend {
	return &dialogBackend{drivertest.New(drivertest.Config{Kind: kind, Namespace: id, PublicHistory: []string{"task", "result"}, ContextBytes: 65536, Models: []driver.Model{{Provider: "local", ID: id}}}), make(chan *dialogWriter, 1), make(chan driver.Answer, 8), make(chan error, 2)}
}
func dialogFixture(t *testing.T, cwd string, instances ...driver.Instance) fixture {
	t.Helper()
	return fixture{}.serve(t, routeWireConfig(t, cwd, instances...))
}
func TestMultiBackendNativeDialogsWire(t *testing.T) {
	cwd := t.TempDir()
	fb := newDialogBackendKind("test", "fake")
	f := dialogFixture(t, cwd, driver.Instance{ID: "test", Kind: "fake", Driver: fb, Health: driver.Ready})
	join := func(routes bool) *wire {
		w := f.connect(t)
		features := []string{"logicalSessionsV1"}
		if routes {
			features = append(features, "modelRoutesV1")
		}
		w.call(proto.MethodClientEnableFeatures, proto.ClientFeatures{Features: features}, nil)
		return w
	}
	a, b, reader := join(true), join(true), join(false)
	preview := callResult[proto.ModelsPreviewResult](a, "models.preview", map[string]any{"cwd": cwd})
	r := preview.Routes[0].RouteID
	opened := callResult[proto.SessionOpened](a, "session.new", map[string]any{"creationId": "dlg-create", "routeId": r, "cwd": cwd})
	h := opened.Session.Session
	m := a.snapshot(h).Meta
	b.snapshot(h)
	reader.snapshot(h)
	writer := <-fb.opened
	entered, release := make(chan struct{}, 1), make(chan struct{})
	fb.Plan("dlg-turn", drivertest.Script{AfterAccept: drivertest.Gate{Entered: entered, Release: release}})
	submit := a.send("session.submit", map[string]any{"session": h, "routeId": r, "expectedSelectionVersion": m.SelectionVersion, "operationId": "dlg-turn", "intent": "next", "text": "perform action"})
	waitRouteSignal(t, entered, 3*time.Second, "turn not admitted")
	turn := "turn-1"
	mk := func(id string) driver.Dialog {
		return driver.Dialog{ID: id, Method: "select", Title: "Command approval", Message: "Run go test in the fixture project only", Options: []string{"Allow this invocation", "Decline"}}
	}
	emit := func(kind driver.EventKind, d driver.Dialog) {
		t.Helper()
		require.NoError(t, fb.Emit(writer.Binding, driver.Event{Kind: kind, TurnID: turn, ItemID: "item-7", Dialog: &d}))
	}
	dialog := func(w *wire) proto.Dialog { return w.singleRouteDialog(h, 2*time.Second) }
	none := func(w *wire) {
		w.until(h, 2*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 0 })
	}
	take := func(id string) driver.Answer {
		t.Helper()
		ans := fb.takeAnswer(t, "no native answer", id)
		require.That(t, ans.ID == id && ans.Source == writer.Source() && ans.TurnID == turn && ans.ItemID == "item-7", ans)
		return ans
	}
	params := func(d proto.Dialog) proto.DialogResponse {
		return proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Value: &d.Options[0]}
	}
	d := mk("native-1")
	emit(driver.ApprovalRequested, d)
	x, y := dialog(a), dialog(b)
	require.That(t, x.ID == y.ID && x.ID != d.ID && x.Message == d.Message && x.BindingEpoch == writer.Source().Epoch && len(x.Raw) == 0, x, y)
	p := params(x)
	none(reader)
	for _, e := range reader.events {
		require.That(t, !strings.Contains(string(e.Data), d.Message), "action leaked to history-only reader")
	}
	reader.fails(proto.CodeUnavailable, "session.dialog", p)
	f.connect(t).fails(proto.CodeUnavailable, "session.dialog", p)
	join(true).fails(proto.CodeUnavailable, "session.dialog", p)
	invalid := p
	invalid.BindingEpoch = nil
	b.fails(proto.CodeUnavailable, "session.dialog", invalid)
	epoch := x.BindingEpoch + 1
	invalid.BindingEpoch = &epoch
	b.fails(proto.CodeUnavailable, "session.dialog", invalid)
	invalid = p
	wider := "Allow forever"
	invalid.Value = &wider
	b.fails(proto.CodeBadRequest, "session.dialog", invalid)
	ai, bi := a.send("session.dialog", p), b.send("session.dialog", p)
	ans := take(d.ID)
	require.That(t, ans.Value != nil && *ans.Value == x.Options[0] && !ans.Cancelled && ans.Confirmed == nil, ans)
	fb.results <- nil
	ea, eb := a.wait(ai, nil), b.wait(bi, nil)
	require.That(t, (ea == nil) != (eb == nil) && (ea == nil || ea.Code == proto.CodeNotFound) && (eb == nil || eb.Code == proto.CodeNotFound), ea, eb)
	none(b)
	close(release)
	var op proto.OperationStatus
	e := a.wait(submit, &op)
	require.That(t, e == nil && op.State == "accepted", op, e)
	// Disconnect preserves an unresolved request but cannot supply a decision.
	d = mk("file-request")
	d.Method = "confirm"
	d.Title = "File change"
	d.Message = "Modify fixture.txt only"
	d.Options = nil
	emit(driver.ApprovalRequested, d)
	x = dialog(b)
	b.c.CloseNow()
	b = join(true)
	y = dialog(b)
	require.That(t, y.ID == x.ID, y, x)
	emit(driver.ApprovalEnded, d)
	none(b)
	yes := true
	v := proto.DialogResponse{Dialog: x.ID, Session: h, BindingEpoch: &x.BindingEpoch, Confirmed: &yes}
	b.fails(proto.CodeNotFound, "session.dialog", v)
	d.ID = "permissions"
	d.Message = "Read fixture.txt for this turn only"
	emit(driver.ApprovalRequested, d)
	x = dialog(a)
	no := false
	fb.results <- nil
	a.call("session.dialog", proto.DialogResponse{Session: h, Dialog: x.ID, BindingEpoch: &x.BindingEpoch, Confirmed: &no}, nil)
	ans = take(d.ID)
	require.That(t, ans.Confirmed != nil && !*ans.Confirmed && !ans.Cancelled, "explicit denial changed", ans)
	// A control sequence could conceal the scope. Refuse the whole request
	// instead of removing it from the label and showing an inaccurate prompt.
	d.ID = "unsafe-label"
	d.Message = "allow \u001b[2Jtool"
	fb.results <- nil
	emit(driver.ApprovalRequested, d)
	ans = take(d.ID)
	require.That(t, ans.Cancelled && ans.Confirmed == nil, ans)
	none(b)
	// A definitive pre-write failure is offered under a fresh token. Neither an
	// old client replay nor an ambiguous outcome is an implicit retry.
	d = mk("retryable")
	emit(driver.ApprovalRequested, d)
	x = dialog(a)
	fb.results <- driver.ErrAnswerNotWritten
	a.fails(proto.CodeUnavailable, "session.dialog", params(x))
	take(d.ID)
	y = dialog(b)
	require.That(t, y.ID != x.ID, "retry reused public token")
	a.fails(proto.CodeNotFound, "session.dialog", params(x))
	fb.results <- errors.Join(driver.ErrDeliveryUnknown, driver.ErrClosed)
	b.fails(proto.CodeUnknown, "session.dialog", params(y))
	take(d.ID)
	b.fails(proto.CodeNotFound, "session.dialog", params(y))
	// Native withdrawal during an outstanding answer wins over a later
	// definitely-not-written error. The occurrence must not be resurrected.
	d = mk("withdraw-inflight")
	emit(driver.ApprovalRequested, d)
	x = dialog(b)
	id := b.send("session.dialog", params(x))
	take(d.ID)
	emit(driver.ApprovalEnded, d)
	barrier := mk("barrier")
	emit(driver.ApprovalRequested, barrier)
	dialog(a)
	fb.results <- driver.ErrAnswerNotWritten
	e = b.wait(id, nil)
	require.That(t, e != nil && e.Code == proto.CodeNotFound, "withdrawn request outcome", e)
	emit(driver.ApprovalEnded, barrier)
	none(a)
	d = mk("timeout")
	d.TimeoutMS = 100
	fb.results <- nil
	emit(driver.ApprovalRequested, d)
	ans = take(d.ID)
	require.That(t, ans.Cancelled && ans.Value == nil && ans.Confirmed == nil, ans)
	none(b)
	// Resume the same native resource under a later epoch. Reusing the same
	// native token on the new binding must not make the earlier wire id valid.
	require.NoError(t, fb.Emit(writer.Binding, driver.Event{Kind: driver.TurnEnded, TurnID: turn}))
	a.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		for _, p := range s.Meta.PendingOperations {
			if p.OperationID == op.OperationID && p.State == "accepted" {
				return false
			}
		}
		return true
	})
	// The uncertain reply is no longer offered to peers, but TurnEnded did
	// not establish resolution of its native request. Do not auto-release.
	a.fails(proto.CodeBusy, "session.close", map[string]any{"session": h})
	a.call("session.close", map[string]any{"session": h, "force": true}, nil)
	next := callResult[proto.OperationStatus](a, "session.submit", map[string]any{"session": h, "routeId": r, "expectedSelectionVersion": m.SelectionVersion, "operationId": "new-generation", "intent": "next", "text": "second turn"})
	writer = <-fb.opened
	turn = next.NativeReceipt
	d = mk("native-1")
	emit(driver.ApprovalRequested, d)
	z := dialog(a)
	require.That(t, z.BindingEpoch != *p.BindingEpoch && z.ID != p.Dialog, z, p)
	a.fails(proto.CodeNotFound, "session.dialog", p)
	old := params(z)
	old.BindingEpoch = p.BindingEpoch
	a.fails(proto.CodeUnavailable, "session.dialog", old)
	cancel := proto.DialogResponse{Session: h, Dialog: z.ID, BindingEpoch: &z.BindingEpoch, Cancelled: true}
	fb.results <- nil
	a.call("session.dialog", cancel, nil)
	ans = take(d.ID)
	require.That(t, ans.Cancelled, ans)
	select {
	case extra := <-fb.answers:
		t.Fatal("extra native reply", extra)
	default:
	}
	// Patch is real transport data, not an observer inside the daemon.
	found := false
	for _, ev := range a.events {
		if ev.Event == proto.EventSessionPatch {
			var patch proto.Patch
			require.NoError(t, json.Unmarshal(ev.Data, &patch))
			if patch.Meta != nil && len(patch.Meta.Dialogs) > 0 && patch.Meta.Dialogs[0].ID == z.ID {
				found = true
			}
		}
	}
	require.That(t, found, "no dialog patch")
}

// Only an explicit target subscription may answer a pre-ACK approval.
func TestMultiBackendHandoffDialogBeforeAck(t *testing.T) {
	cwd := t.TempDir()
	src, dst := newDialogBackendKind("a", "fake"), newDialogBackendKind("b", "fake")
	f := dialogFixture(t, cwd, driver.Instance{ID: "a", Kind: "fake", Health: driver.Ready, Driver: src}, driver.Instance{ID: "b", Kind: "fake", Health: driver.Ready, Driver: dst})
	sender, answerer := f.connect(t), f.connect(t)
	for _, w := range []*wire{sender, answerer} {
		w.call("client.enableFeatures", proto.ClientFeatures{Features: []string{"logicalSessionsV1", "modelRoutesV1"}}, nil)
	}
	preview := callResult[proto.ModelsPreviewResult](sender, "models.preview", map[string]string{"cwd": cwd})
	routes := map[string]string{}
	for _, r := range preview.Routes {
		routes[r.BackendID] = r.RouteID
	}
	opened := callResult[proto.SessionOpened](sender, "session.new", map[string]string{"cwd": cwd, "routeId": routes["a"], "creationId": "source"})
	h := opened.Session.Session
	meta := sender.snapshot(h).Meta
	answerer.snapshot(h)
	sw := <-src.opened
	submit := func(target, txt string, v uint64) uint64 {
		return sender.send("session.submit", map[string]any{"session": h, "routeId": routes[target], "operationId": target, "expectedSelectionVersion": v, "text": txt, "intent": "next"})
	}
	var op proto.OperationStatus
	err := sender.wait(submit("a", "task", meta.SelectionVersion), &op)
	require.That(t, err == nil && op.State == "accepted", op, err)
	require.NoError(t, src.AppendAssistant(sw.Source().Key, op.NativeReceipt, "answer", "result"))
	require.NoError(t, src.Emit(sw.Binding, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}))
	waitFor(t, 2*time.Second, "confirmed source", func() bool {
		sender.call("operations.get", map[string]string{"operationId": "a"}, &op)
		return op.State == "completed"
	})
	pick := callResult[proto.SelectionResult](sender, "session.selectRoute", map[string]any{"session": h, "routeId": routes["b"], "expectedSelectionVersion": meta.SelectionVersion})
	entered, release := make(chan struct{}, 1), make(chan struct{})
	dst.Plan("b", drivertest.Script{AfterAccept: drivertest.Gate{Entered: entered, Release: release}})
	id := submit("b", "new input", pick.SelectionVersion)
	waitRouteSignal(t, entered, 3*time.Second, "no target send")
	dw := <-dst.opened
	d := driver.Dialog{ID: "42/occurrence-1", Method: "input", Title: "Tool input", Message: "Which fixture file?"}
	require.NoError(t, dst.Emit(dw.Binding, driver.Event{Kind: driver.ApprovalRequested, TurnID: "turn-1", ItemID: "input-1", Dialog: &d}))
	var pending proto.OperationStatus
	answerer.call("operations.get", proto.OperationRef{OperationID: "b"}, &pending)
	require.That(t, pending.TargetLogicalID != "" && pending.TargetLogicalID != meta.LogicalID && pending.State == "send_attempting", pending)
	target := coldEdge(t, edgeFixture{fixture: f, w: answerer}, pending.TargetLogicalID)
	q := answerer.singleRouteDialog(target.Session, 3*time.Second)
	require.That(t, q.BindingEpoch == dw.Source().Epoch && q.Message == d.Message && len(answerer.snapshot(h).Meta.Dialogs) == 0, q)
	choice := "fixture.txt"
	v := proto.DialogResponse{Session: h, Dialog: q.ID, BindingEpoch: &meta.BindingEpoch, Value: &choice}
	answerer.fails(proto.CodeNotFound, "session.dialog", v)
	v.Session = target.Session
	stale := q.BindingEpoch + 1
	v.BindingEpoch = &stale
	answerer.fails(proto.CodeUnavailable, "session.dialog", v)
	v.BindingEpoch = &q.BindingEpoch
	dst.results <- nil
	answerer.call("session.dialog", v, nil)
	got := <-dst.answers
	require.That(t, got.Source == dw.Source() && got.ID == d.ID && got.Value != nil && *got.Value == choice, got)
	select {
	case extra := <-src.answers:
		t.Fatal("source got target answer", extra)
	default:
	}
	close(release)
	err = sender.wait(id, &op)
	require.That(t, err == nil && op.State == "accepted" && op.TargetLogicalID == target.LogicalID, op, err)
	if dst.Counts().AcceptedTurns != 1 {
		t.Fatal(dst.Counts())
	}
}
