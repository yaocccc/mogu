//go:build linux

package daemon_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestCodexWriterTrustWire(t *testing.T) {
	e, events := notifyFixture(t)
	config := filepath.Join(e.cxHome, "fixture.json")
	writeJSON(t, config, map[string]any{
		"requests":        []string{"command", "command", "permissions", "file", "input"},
		"sessionApproval": "host", "pathPermissions": true, "choiceOptions": true,
	})
	o := callResult[proto.SessionOpened](e.w, "session.new", proto.SessionNewParams{Cwd: e.root, CreationID: "fresh", RouteID: e.cx})
	h := o.Session.Session
	m := e.w.snapshot(h).Meta
	dialog := func(kind string) proto.Dialog {
		t.Helper()
		events.next(t, kind+".required")
		return e.w.until(h, 2*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta.Dialogs[0]
	}
	trust := func(d proto.Dialog) proto.DialogResponse {
		return proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, TrustSession: true}
	}
	e.submit(h, e.cx, "one", "first turn", m.SelectionVersion, "accepted")
	d := dialog("approval")
	require.That(t, d.CanTrustSession && d.Method == "select" && len(d.Options) == 3, d)
	// A native host grant must not implicitly trust the writer.
	e.w.call("session.dialog", proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Value: &d.Options[2]}, nil)
	d = dialog("approval")
	v := trust(d)
	wrong := d.BindingEpoch + 1
	bad := v
	bad.BindingEpoch = &wrong
	e.w.fails(proto.CodeUnavailable, "session.dialog", bad)
	yes := true
	for _, bad := range []proto.DialogResponse{{Value: &d.Options[1]}, {Confirmed: &yes}, {Cancelled: true}} {
		bad.Session, bad.Dialog, bad.BindingEpoch, bad.TrustSession = h, d.ID, &d.BindingEpoch, true
		e.w.fails(proto.CodeBadRequest, "session.dialog", bad)
	}
	e.w.call("session.dialog", v, nil)
	e.w.fails(proto.CodeNotFound, "session.dialog", v)
	// Neither hidden approval should have produced a webhook. The input
	// still needs a human choice, even though it is also a select dialog.
	q := dialog("input")
	require.That(t, !q.CanTrustSession && q.Method == "select" && len(q.Options) == 2, q)
	e.w.fails(proto.CodeBadRequest, "session.dialog", trust(q))
	e.w.call("session.dialog", proto.DialogResponse{Session: h, Dialog: q.ID, BindingEpoch: &q.BindingEpoch, Value: &q.Options[0]}, nil)
	events.next(t, "turn.completed")
	e.await(t, "one", "completed")
	require.That(t, e.cxCount(t, "command-session") == 1 && e.cxCount(t, "command-accepted") == 2 && e.cxCount(t, "permissions-accepted") == 1 && e.cxCount(t, "file-accepted") == 1 && e.cxCount(t, "invalid-answer") == 0, "wrong native trust payload")

	// A second client on the live writer inherits trust, even before the
	// turn ACK. Closing and resuming that same native thread must not.
	writeJSON(t, config, map[string]any{"requests": []string{"command"}, "localDecisions": true, "approvalBeforeAck": true})
	e.w = recoveryPeer(t, e.fixture)
	e.w.snapshot(h)
	e.submit(h, e.cx, "two", "second turn", m.SelectionVersion, "accepted")
	events.next(t, "turn.completed")
	e.await(t, "two", "completed")
	require.That(t, e.cxCount(t, "command-accepted") == 3 && e.cxCount(t, "command-session") == 1, "trusted reply was not one-time")
	e.w.call("session.close", proto.SessionCloseParams{Session: h}, nil)
	writeJSON(t, config, map[string]any{"requests": []string{"command"}, "localDecisions": true})
	e.submit(h, e.cx, "three", "new binding", m.SelectionVersion, "accepted")
	fresh := dialog("approval")
	require.That(t, fresh.CanTrustSession && fresh.Method == "confirm" && fresh.BindingEpoch != d.BindingEpoch, fresh)
	e.w.fails(proto.CodeNotFound, "session.dialog", v)
	e.w.call("session.dialog", trust(fresh), nil)
	events.next(t, "turn.completed")
	require.That(t, e.cxCount(t, "command-accepted") == 4 && e.cxCount(t, "unexpected-answer") == 0, "wrong resumed answer")
}

func TestLegacyPiRejectsTrust(t *testing.T) {
	f := setup(t, 0)
	w := f.connect(t)
	h := w.create().Session
	w.snapshot(h)
	id := w.send(proto.MethodSessionPrompt, proto.PromptParams{Session: h, Text: "/ask"})
	d := w.until(h, 2*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta.Dialogs[0]
	require.That(t, !d.CanTrustSession && d.Method == "confirm", d)
	yes := true
	v := proto.DialogResponse{Session: h, Dialog: d.ID, Confirmed: &yes, TrustSession: true}
	w.fails(proto.CodeBadRequest, proto.MethodSessionDialog, v)
	v.TrustSession = false
	w.call(proto.MethodSessionDialog, v, nil)
	if err := w.wait(id, nil); err != nil {
		t.Fatal(err)
	}
}

// A controlled responder lets native withdrawal and the next request arrive
// before the explicit reply completes, including a failed trust attempt.
func TestWriterTrustInFlight(t *testing.T) {
	cwd := t.TempDir()
	fb := newDialogBackend("test")
	f := dialogFixture(t, cwd, driver.Instance{ID: "test", Kind: "fake", Driver: fb, Health: driver.Ready})
	w := recoveryPeer(t, f)
	var preview proto.ModelsPreviewResult
	w.call("models.preview", proto.ModelsPreviewParams{Cwd: cwd}, &preview)
	o := callResult[proto.SessionOpened](w, "session.new", proto.SessionNewParams{Cwd: cwd, CreationID: "trust", RouteID: preview.Routes[0].RouteID})
	h := o.Session.Session
	w.snapshot(h)
	writer := <-fb.opened
	emit := func(kind driver.EventKind, id string, eligible bool) {
		t.Helper()
		d := driver.Dialog{ID: id, Title: id, Method: "confirm", CanTrustSession: eligible}
		require.NoError(t, fb.Emit(writer.Binding, driver.Event{Kind: kind, TurnID: "turn", ItemID: id, Dialog: &d}))
	}
	dialog := func(title string) proto.Dialog {
		t.Helper()
		return w.until(h, 2*time.Second, func(s proto.Snapshot) bool {
			return len(s.Meta.Dialogs) == 1 && s.Meta.Dialogs[0].Title == title
		}).Meta.Dialogs[0]
	}
	take := func(id string) {
		t.Helper()
		select {
		case a := <-fb.answers:
			require.That(t, a.ID == id && a.ApproveOnce && !a.Cancelled && a.Confirmed == nil && a.Value == nil, a)
		case <-time.After(2 * time.Second):
			t.Fatal("no native answer", id)
		}
	}
	emit(driver.ApprovalRequested, "first", true)
	for _, step := range []struct {
		current, next string
		err           error
	}{{"first", "second", driver.ErrDeliveryUnknown}, {"second", "third", nil}} {
		d := dialog(step.current)
		id := w.send("session.dialog", proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, TrustSession: true})
		take(step.current)
		emit(driver.ApprovalEnded, step.current, true)
		emit(driver.ApprovalRequested, step.next, true)
		emit(driver.ApprovalRequested, "barrier", false)
		barrier := dialog("barrier")
		require.That(t, !barrier.CanTrustSession, barrier)
		select {
		case a := <-fb.answers:
			t.Fatal("approved before successful trust", a)
		default:
		}
		fb.results <- step.err
		err := w.wait(id, nil)
		require.That(t, step.err == nil && err == nil || step.err != nil && err != nil && err.Code == proto.CodeUnknown, err)
		if step.err == nil {
			take(step.next)
			fb.results <- driver.ErrAnswerNotWritten
		}
		emit(driver.ApprovalEnded, "barrier", false)
	}
	// A definitely unwritten automatic grant falls back to a human choice,
	// not another automatic attempt.
	dialog("third")
}

// Trust also covers approvals of any type already shown on the same writer,
// but only after the explicit reply succeeds. Questions and claimed replies
// keep their own answer; nothing is answered twice.
func TestWriterTrustPendingApprovals(t *testing.T) {
	cwd := t.TempDir()
	fb := newDialogBackend("test")
	f := dialogFixture(t, cwd, driver.Instance{ID: "test", Kind: "fake", Driver: fb, Health: driver.Ready})
	w := recoveryPeer(t, f)
	var preview proto.ModelsPreviewResult
	w.call("models.preview", proto.ModelsPreviewParams{Cwd: cwd}, &preview)
	o := callResult[proto.SessionOpened](w, "session.new", proto.SessionNewParams{Cwd: cwd, CreationID: "pending", RouteID: preview.Routes[0].RouteID})
	h := o.Session.Session
	w.snapshot(h)
	writer := <-fb.opened
	emit := func(d driver.Dialog) {
		t.Helper()
		require.NoError(t, fb.Emit(writer.Binding, driver.Event{Kind: driver.ApprovalRequested, TurnID: "turn", ItemID: d.ID, Dialog: &d}))
	}
	emit(driver.Dialog{ID: "cmd", Title: "cmd", Method: "confirm", ApprovalType: "commandExecution", CanTrustSession: true})
	emit(driver.Dialog{ID: "net", Title: "net", Method: "select", Options: []string{"Decline", "Allow once", "Allow this host for this session"}, ApprovalType: "commandExecution", CanTrustSession: true})
	emit(driver.Dialog{ID: "perm", Title: "perm", Method: "confirm", ApprovalType: "permissions", CanTrustSession: true})
	emit(driver.Dialog{ID: "refused", Title: "refused", Method: "confirm", ApprovalType: "fileChange", CanTrustSession: true})
	emit(driver.Dialog{ID: "ask", Title: "ask", Method: "select", Options: []string{"A", "B"}})
	byTitle := func(s proto.Snapshot) map[string]proto.Dialog {
		m := map[string]proto.Dialog{}
		for _, d := range s.Meta.Dialogs {
			m[d.Title] = d
		}
		return m
	}
	shown := func(titles ...string) map[string]proto.Dialog {
		t.Helper()
		return byTitle(w.until(h, 2*time.Second, func(s proto.Snapshot) bool {
			m := byTitle(s)
			for _, title := range titles {
				if _, ok := m[title]; !ok {
					return false
				}
			}
			return len(m) == len(titles)
		}))
	}
	take := func() driver.Answer {
		t.Helper()
		select {
		case a := <-fb.answers:
			return a
		case <-time.After(2 * time.Second):
			t.Fatal("no native answer")
		}
		return driver.Answer{}
	}
	quiet := func() {
		t.Helper()
		select {
		case a := <-fb.answers:
			t.Fatal("unexpected answer", a)
		case <-time.After(200 * time.Millisecond):
		}
	}
	trust := func(d proto.Dialog) uint64 {
		return w.send("session.dialog", proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, TrustSession: true})
	}
	all := shown("cmd", "net", "perm", "refused", "ask")

	// A definitely unwritten trust reply grants nothing.
	id := trust(all["cmd"])
	a := take()
	require.That(t, a.ID == "cmd" && a.ApproveOnce, a)
	fb.results <- driver.ErrAnswerNotWritten
	require.That(t, w.wait(id, nil) != nil, "failed trust reported success")
	all = shown("cmd", "net", "perm", "refused", "ask")
	quiet()

	// A refusal still in flight is not converted into an approval.
	no := false
	r := all["refused"]
	refusal := w.send("session.dialog", proto.DialogResponse{Session: h, Dialog: r.ID, BindingEpoch: &r.BindingEpoch, Confirmed: &no})
	a = take()
	require.That(t, a.ID == "refused" && a.Confirmed != nil && !*a.Confirmed && !a.ApproveOnce, a)
	id = trust(all["cmd"])
	a = take()
	require.That(t, a.ID == "cmd" && a.ApproveOnce, a)
	// A request that expires while trust is pending can only be cancelled.
	emit(driver.Dialog{ID: "expired", Title: "expired", Method: "confirm", ApprovalType: "permissions", CanTrustSession: true, TimeoutMS: 50})
	a = take()
	require.That(t, a.ID == "expired" && a.Cancelled && !a.ApproveOnce && a.Confirmed == nil && a.Value == nil, a)
	for range 3 { // refusal, trust and timeout, in any completion order
		fb.results <- nil
	}
	require.That(t, w.wait(refusal, nil) == nil, "refusal failed")
	require.That(t, w.wait(id, nil) == nil, "trust failed")
	got := map[string]bool{}
	for range 2 {
		a = take()
		require.That(t, a.ApproveOnce && !a.Cancelled && a.Confirmed == nil && a.Value == nil && !got[a.ID], a)
		got[a.ID] = true
		fb.results <- nil
	}
	require.That(t, got["net"] && got["perm"], got)
	q := shown("ask")["ask"]
	require.That(t, !q.CanTrustSession, q)
	quiet()
	id = w.send("session.dialog", proto.DialogResponse{Session: h, Dialog: q.ID, BindingEpoch: &q.BindingEpoch, Value: &q.Options[1]})
	a = take()
	require.That(t, a.ID == "ask" && a.Value != nil && *a.Value == "B" && !a.ApproveOnce, a)
	fb.results <- nil
	require.That(t, w.wait(id, nil) == nil, "answer failed")
	quiet()
}
