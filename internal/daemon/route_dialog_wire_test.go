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
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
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
func newDialogBackend(id string) *dialogBackend {
	return &dialogBackend{drivertest.New(drivertest.Config{Namespace: id, PublicHistory: []string{"task", "result"}, ContextBytes: 65536, Models: []driver.Model{{Provider: "local", ID: id}}}), make(chan *dialogWriter, 1), make(chan driver.Answer, 8), make(chan error, 2)}
}
func dialogFixture(t *testing.T, cwd string, instances ...driver.Instance) fixture {
	t.Helper()
	reg, err := driver.NewRegistry(instances...)
	if err != nil {
		t.Fatal(err)
	}
	s, err := daemon.New(daemon.Config{Token: "secret", Cwd: cwd, StateDir: cwd + "/state", Backends: reg, NoPlanUsage: true})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.LocalHandler())
	t.Cleanup(func() { s.Close(); srv.Close() })
	return fixture{s: s, url: "ws" + strings.TrimPrefix(srv.URL, "http") + proto.WSPath}
}
func TestMultiBackendNativeDialogsWire(t *testing.T) {
	cwd := t.TempDir()
	fb := newDialogBackend("test")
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
	var preview proto.ModelsPreviewResult
	a.call("models.preview", map[string]any{"cwd": cwd}, &preview)
	r := preview.Routes[0].RouteID
	var opened proto.SessionOpened
	a.call("session.new", map[string]any{"creationId": "dlg-create", "routeId": r, "cwd": cwd}, &opened)
	h := opened.Session.Session
	m := a.snapshot(h).Meta
	b.snapshot(h)
	reader.snapshot(h)
	writer := <-fb.opened
	entered, release := make(chan struct{}, 1), make(chan struct{})
	fb.Plan("dlg-turn", drivertest.Script{AfterAccept: drivertest.Gate{Entered: entered, Release: release}})
	submit := a.send("session.submit", map[string]any{"session": h, "routeId": r, "expectedSelectionVersion": m.SelectionVersion, "operationId": "dlg-turn", "intent": "next", "text": "perform action"})
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("turn not admitted")
	}
	turn := "turn-1"
	mk := func(id string) driver.Dialog {
		return driver.Dialog{ID: id, Method: "select", Title: "Command approval", Message: "Run go test in the fixture project only", Options: []string{"Allow this invocation", "Decline"}}
	}
	emit := func(kind driver.EventKind, d driver.Dialog) {
		t.Helper()
		if err := fb.Emit(writer.Binding, driver.Event{Kind: kind, TurnID: turn, ItemID: "item-7", Dialog: &d}); err != nil {
			t.Fatal(err)
		}
	}
	dialog := func(w *wire) proto.Dialog {
		t.Helper()
		return w.until(h, 2*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta.Dialogs[0]
	}
	none := func(w *wire) {
		w.until(h, 2*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 0 })
	}
	take := func(id string) driver.Answer {
		t.Helper()
		select {
		case ans := <-fb.answers:
			if ans.ID != id || ans.Source != writer.Source() || ans.TurnID != turn || ans.ItemID != "item-7" {
				t.Fatal(ans)
			}
			return ans
		case <-time.After(2 * time.Second):
			t.Fatal("no native answer", id)
		}
		return driver.Answer{}
	}
	params := func(d proto.Dialog) proto.DialogResponse {
		return proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Value: &d.Options[0]}
	}
	d := mk("native-1")
	emit(driver.ApprovalRequested, d)
	x, y := dialog(a), dialog(b)
	if x.ID != y.ID || x.ID == d.ID || x.Message != d.Message || x.BindingEpoch != writer.Source().Epoch || len(x.Raw) != 0 {
		t.Fatal(x, y)
	}
	p := params(x)
	none(reader)
	for _, e := range reader.events {
		if strings.Contains(string(e.Data), d.Message) {
			t.Fatal("action leaked to history-only reader")
		}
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
	if ans.Value == nil || *ans.Value != x.Options[0] || ans.Cancelled || ans.Confirmed != nil {
		t.Fatal(ans)
	}
	fb.results <- nil
	ea, eb := a.wait(ai, nil), b.wait(bi, nil)
	if (ea == nil) == (eb == nil) || ea != nil && ea.Code != proto.CodeNotFound || eb != nil && eb.Code != proto.CodeNotFound {
		t.Fatal(ea, eb)
	}
	none(b)
	close(release)
	var op proto.OperationStatus
	if e := a.wait(submit, &op); e != nil || op.State != "accepted" {
		t.Fatal(op, e)
	}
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
	if y.ID != x.ID {
		t.Fatal(y, x)
	}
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
	if ans.Confirmed == nil || *ans.Confirmed || ans.Cancelled {
		t.Fatal("explicit denial changed", ans)
	}
	// A control sequence could conceal the scope. Refuse the whole request
	// instead of removing it from the label and showing an inaccurate prompt.
	d.ID = "unsafe-label"
	d.Message = "allow \u001b[2Jtool"
	fb.results <- nil
	emit(driver.ApprovalRequested, d)
	if ans = take(d.ID); !ans.Cancelled || ans.Confirmed != nil {
		t.Fatal(ans)
	}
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
	if y.ID == x.ID {
		t.Fatal("retry reused public token")
	}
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
	if e := b.wait(id, nil); e == nil || e.Code != proto.CodeNotFound {
		t.Fatal("withdrawn request outcome", e)
	}
	emit(driver.ApprovalEnded, barrier)
	none(a)
	d = mk("timeout")
	d.TimeoutMS = 100
	fb.results <- nil
	emit(driver.ApprovalRequested, d)
	ans = take(d.ID)
	if !ans.Cancelled || ans.Value != nil || ans.Confirmed != nil {
		t.Fatal(ans)
	}
	none(b)
	// Resume the same native resource under a later epoch. Reusing the same
	// native token on the new binding must not make the earlier wire id valid.
	if err := fb.Emit(writer.Binding, driver.Event{Kind: driver.TurnEnded, TurnID: turn}); err != nil {
		t.Fatal(err)
	}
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
	var next proto.OperationStatus
	a.call("session.submit", map[string]any{"session": h, "routeId": r, "expectedSelectionVersion": m.SelectionVersion, "operationId": "new-generation", "intent": "next", "text": "second turn"}, &next)
	writer = <-fb.opened
	turn = next.NativeReceipt
	d = mk("native-1")
	emit(driver.ApprovalRequested, d)
	z := dialog(a)
	if z.BindingEpoch == *p.BindingEpoch || z.ID == p.Dialog {
		t.Fatal(z, p)
	}
	a.fails(proto.CodeNotFound, "session.dialog", p)
	old := params(z)
	old.BindingEpoch = p.BindingEpoch
	a.fails(proto.CodeUnavailable, "session.dialog", old)
	cancel := proto.DialogResponse{Session: h, Dialog: z.ID, BindingEpoch: &z.BindingEpoch, Cancelled: true}
	fb.results <- nil
	a.call("session.dialog", cancel, nil)
	ans = take(d.ID)
	if !ans.Cancelled {
		t.Fatal(ans)
	}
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
			if err := json.Unmarshal(ev.Data, &patch); err != nil {
				t.Fatal(err)
			}
			if patch.Meta != nil && len(patch.Meta.Dialogs) > 0 && patch.Meta.Dialogs[0].ID == z.ID {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("no dialog patch")
	}
}

// The destination can ask before its acceptance has switched the logical
// segment. The source epoch is no authority to answer that request.
func TestMultiBackendHandoffDialogBeforeAck(t *testing.T) {
	cwd := t.TempDir()
	src, dst := newDialogBackend("a"), newDialogBackend("b")
	f := dialogFixture(t, cwd, driver.Instance{ID: "a", Kind: "fake", Health: driver.Ready, Driver: src}, driver.Instance{ID: "b", Kind: "fake", Health: driver.Ready, Driver: dst})
	sender, answerer := f.connect(t), f.connect(t)
	for _, w := range []*wire{sender, answerer} {
		w.call("client.enableFeatures", proto.ClientFeatures{Features: []string{"logicalSessionsV1", "modelRoutesV1"}}, nil)
	}
	var preview proto.ModelsPreviewResult
	sender.call("models.preview", map[string]string{"cwd": cwd}, &preview)
	routes := map[string]string{}
	for _, r := range preview.Routes {
		routes[r.BackendID] = r.RouteID
	}
	var opened proto.SessionOpened
	sender.call("session.new", map[string]string{"cwd": cwd, "routeId": routes["a"], "creationId": "source"}, &opened)
	h := opened.Session.Session
	meta := sender.snapshot(h).Meta
	answerer.snapshot(h)
	sw := <-src.opened
	submit := func(target, txt string, v uint64) uint64 {
		return sender.send("session.submit", map[string]any{"session": h, "routeId": routes[target], "operationId": target, "expectedSelectionVersion": v, "text": txt, "intent": "next"})
	}
	var op proto.OperationStatus
	if err := sender.wait(submit("a", "task", meta.SelectionVersion), &op); err != nil || op.State != "accepted" {
		t.Fatal(op, err)
	}
	if err := src.AppendAssistant(sw.Source().Key, op.NativeReceipt, "answer", "result"); err != nil {
		t.Fatal(err)
	}
	if err := src.Emit(sw.Binding, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, "confirmed source", func() bool {
		sender.call("operations.get", map[string]string{"operationId": "a"}, &op)
		return op.State == "completed"
	})
	var pick proto.SelectionResult
	sender.call("session.selectRoute", map[string]any{"session": h, "routeId": routes["b"], "expectedSelectionVersion": meta.SelectionVersion}, &pick)
	entered, release := make(chan struct{}, 1), make(chan struct{})
	dst.Plan("b", drivertest.Script{AfterAccept: drivertest.Gate{Entered: entered, Release: release}})
	id := submit("b", "new input", pick.SelectionVersion)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no target send")
	}
	dw := <-dst.opened
	d := driver.Dialog{ID: "42/occurrence-1", Method: "input", Title: "Tool input", Message: "Which fixture file?"}
	if err := dst.Emit(dw.Binding, driver.Event{Kind: driver.ApprovalRequested, TurnID: "turn-1", ItemID: "input-1", Dialog: &d}); err != nil {
		t.Fatal(err)
	}
	s := answerer.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 })
	q := s.Meta.Dialogs[0]
	if q.BindingEpoch != dw.Source().Epoch || q.BindingEpoch == sw.Source().Epoch || q.Message != d.Message {
		t.Fatal(q)
	}
	choice := "fixture.txt"
	v := proto.DialogResponse{Session: h, Dialog: q.ID, BindingEpoch: &meta.BindingEpoch, Value: &choice}
	answerer.fails(proto.CodeUnavailable, "session.dialog", v)
	v.BindingEpoch = &q.BindingEpoch
	dst.results <- nil
	answerer.call("session.dialog", v, nil)
	got := <-dst.answers
	if got.Source != dw.Source() || got.ID != d.ID || got.Value == nil || *got.Value != choice {
		t.Fatal(got)
	}
	select {
	case extra := <-src.answers:
		t.Fatal("source got target answer", extra)
	default:
	}
	close(release)
	if err := sender.wait(id, &op); err != nil || op.State != "accepted" {
		t.Fatal(op, err)
	}
	if dst.Counts().AcceptedTurns != 1 {
		t.Fatal(dst.Counts())
	}
}
