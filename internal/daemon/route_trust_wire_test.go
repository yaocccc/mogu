//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestCodexDirectoryTrustWire(t *testing.T) {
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
		return e.w.singleRouteDialog(h, 2*time.Second)
	}
	trust := func(d proto.Dialog) proto.DialogResponse {
		return proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, TrustDirectory: true}
	}
	e.submit(h, e.cx, "one", "first turn", m.SelectionVersion, "accepted")
	d := dialog("approval")
	require.That(t, d.TrustDirectory == e.root && d.Method == "select" && len(d.Options) == 3, d)
	// A native host grant must not implicitly trust the writer.
	e.w.call("session.dialog", proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Value: &d.Options[2]}, nil)
	d = dialog("approval")
	v := trust(d)
	// An unknown key alone is not an answer and must not grant trust.
	e.w.fails(proto.CodeBadRequest, "session.dialog", map[string]any{
		"session": h, "dialog": d.ID, "bindingEpoch": d.BindingEpoch, "trustSession": true,
	})
	// Duplicate/aliased keys and even null answer fields must not be
	// normalized into a durable grant. The same request remains actionable.
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	for _, extra := range []string{
		`"trustDirectory":false`, `"TrustDirectory":false`, `"confirmed":false,"confirmed":null`,
		`"value":null`, `"cancelled":false`, `"trustSession":false`, `"dialog":"other"`,
	} {
		e.w.fails(proto.CodeBadRequest, "session.dialog", json.RawMessage("{"+extra+","+string(raw[1:])))
	}
	wrong := d.BindingEpoch + 1
	bad := v
	bad.BindingEpoch = &wrong
	e.w.fails(proto.CodeUnavailable, "session.dialog", bad)
	yes := true
	for _, bad := range []proto.DialogResponse{{Value: &d.Options[1]}, {Confirmed: &yes}, {Cancelled: true}} {
		bad.Session, bad.Dialog, bad.BindingEpoch, bad.TrustDirectory = h, d.ID, &d.BindingEpoch, true
		e.w.fails(proto.CodeBadRequest, "session.dialog", bad)
	}
	e.w.call("session.dialog", v, nil)
	e.w.fails(proto.CodeNotFound, "session.dialog", v)
	// Neither hidden approval should have produced a notification. The input
	// still needs a human choice, even though it is also a select dialog.
	q := dialog("input")
	require.That(t, q.TrustDirectory == "" && q.Method == "select" && len(q.Options) == 2, q)
	e.w.fails(proto.CodeBadRequest, "session.dialog", trust(q))
	e.w.call("session.dialog", proto.DialogResponse{Session: h, Dialog: q.ID, BindingEpoch: &q.BindingEpoch, Value: &q.Options[0]}, nil)
	events.next(t, "turn.completed")
	e.await(t, "one", "completed")
	require.That(t, e.cxCount(t, "command-session") == 1 && e.cxCount(t, "command-accepted") == 2 && e.cxCount(t, "permissions-accepted") == 1 && e.cxCount(t, "file-accepted") == 1 && e.cxCount(t, "invalid-answer") == 0, "wrong native trust payload")

	// A second client on the live writer inherits trust, even before the
	// turn ACK. The next binding inherits the same directory rule too.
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
	events.next(t, "turn.completed")
	e.await(t, "three", "completed")
	// Revocation takes effect on an already-open writer.
	writeJSON(t, filepath.Join(e.root, "state", proto.DaemonConfigFile), map[string]any{"trustedDirectories": []string{}})
	e.submit(h, e.cx, "four", "revoked", m.SelectionVersion, "accepted")
	fresh := dialog("approval")
	require.That(t, fresh.TrustDirectory == e.root && fresh.Method == "confirm" && fresh.BindingEpoch != d.BindingEpoch, fresh)
	e.w.fails(proto.CodeNotFound, "session.dialog", v)
	e.w.call("session.dialog", trust(fresh), nil)
	events.next(t, "turn.completed")
	require.That(t, e.cxCount(t, "command-accepted") == 5 && e.cxCount(t, "unexpected-answer") == 0, "wrong resumed answer")
}

// Trust granted from any approval type covers every other supported type on
// the same writer: file, managed network (one-time only), command and
// permissions. Ordinary questions are not approvals and stay manual.
func TestCodexDirectoryTrustAcrossTypes(t *testing.T) {
	e, events := notifyFixture(t)
	config := filepath.Join(e.cxHome, "fixture.json")
	for i, requests := range [][]string{
		{"file", "network", "command", "permissions"},
		{"network", "file", "permissions", "command"},
		{"permissions", "command", "network", "file"},
	} {
		writeJSON(t, filepath.Join(e.root, "state", proto.DaemonConfigFile), map[string]any{})
		start := requests[0]
		writeJSON(t, config, map[string]any{"requests": requests, "pathPermissions": true})
		o := callResult[proto.SessionOpened](e.w, "session.new", proto.SessionNewParams{Cwd: e.root, CreationID: "types-" + start, RouteID: e.cx})
		h := o.Session.Session
		m := e.w.snapshot(h).Meta
		e.submit(h, e.cx, "op-"+start, "trust from "+start, m.SelectionVersion, "accepted")
		events.next(t, "approval.required")
		d := e.w.singleRouteDialog(h, 2*time.Second)
		// Without native acceptForSession the host approval is a one-time confirm.
		require.That(t, d.TrustDirectory == e.root && d.Method == "confirm" && len(d.Options) == 0, start, d)
		e.w.call("session.dialog", proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, TrustDirectory: true}, nil)
		events.next(t, "turn.completed")
		e.await(t, "op-"+start, "completed")
		for _, kind := range requests {
			got := e.cxCount(t, kind+"-accepted")
			require.That(t, got == i+1, start, kind, got)
		}
		require.That(t, e.cxCount(t, "invalid-answer") == 0 && e.cxCount(t, "unexpected-answer") == 0 && e.cxCount(t, "command-session") == 0, "wrong native payload")
	}
}

func (fb *dialogBackend) openTrustSession(w *wire, cwd, id string) (string, *dialogWriter) {
	preview := callResult[proto.ModelsPreviewResult](w, "models.preview", proto.ModelsPreviewParams{Cwd: cwd})
	o := callResult[proto.SessionOpened](w, "session.new", proto.SessionNewParams{Cwd: cwd, CreationID: id, RouteID: preview.Routes[0].RouteID})
	w.snapshot(o.Session.Session)
	return o.Session.Session, <-fb.opened
}

func TestDirectoryTrustAcrossSessionsAndRestart(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "child")
	require.NoError(t, os.Mkdir(child, 0700))
	state := filepath.Join(root, "state")
	path := filepath.Join(state, proto.DaemonConfigFile)
	fb := newDialogBackendKind("test", "codex")
	cfg := routeWireConfig(t, root, driver.Instance{ID: "test", Kind: "codex", Driver: fb, Health: driver.Ready})
	f, stop := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	request := func(cwd, id string) string {
		t.Helper()
		h, writer := fb.openTrustSession(w, cwd, id)
		d := driver.Dialog{ID: id, Title: id, Method: "confirm", CanApproveOnce: true}
		require.NoError(t, fb.Emit(writer.Binding, driver.Event{Kind: driver.ApprovalRequested, TurnID: "turn", ItemID: id, Dialog: &d}))
		return h
	}
	approved := func(id string) {
		t.Helper()
		a := fb.takeAnswer(t, "not approved", id)
		require.That(t, a.ID == id && a.ApproveOnce, a)
		fb.results <- nil
	}
	other := request(root, "pending")
	require.That(t, w.singleRouteDialog(other, 2*time.Second).TrustDirectory == root, "wrong cwd")
	h := request(root, "grant")
	d := w.singleRouteDialog(h, 2*time.Second)
	id := w.send("session.dialog", proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, TrustDirectory: true})
	approved("grant")
	require.That(t, w.wait(id, nil) == nil, "failed to persist")
	approved("pending")
	stop()
	f, _ = recoveryDaemon(t, cfg)
	w = recoveryPeer(t, f)
	request(root, "restarted")
	approved("restarted")
	require.That(t, w.singleRouteDialog(request(child, "descendant"), 2*time.Second).TrustDirectory == child, "descendant inherited trust")
	writeJSON(t, path, map[string]any{"trustAll": true})
	request(child, "global")
	approved("global")
	writeJSON(t, path, map[string]any{"trustAll": false})
	require.That(t, w.singleRouteDialog(request(child, "revoked"), 2*time.Second).TrustDirectory == child, "global grant survived revocation")
}

func TestPiRejectsDirectoryTrust(t *testing.T) {
	f := setup(t, 0)
	w := f.connect(t)
	i := w.create()
	h := i.Session
	w.snapshot(h)
	q := submitParams(i, "/ask")
	id := w.send(proto.MethodSessionSubmit, q)
	d := w.singleRouteDialog(h, 2*time.Second)
	require.That(t, d.TrustDirectory == "" && d.Method == "confirm", d)
	yes := true
	v := proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, TrustDirectory: true}
	w.fails(proto.CodeBadRequest, proto.MethodSessionDialog, v)
	v.Confirmed = &yes
	w.fails(proto.CodeBadRequest, proto.MethodSessionDialog, v)
	v.TrustDirectory = false
	w.call(proto.MethodSessionDialog, v, nil)
	var op proto.OperationStatus
	w.mustWait(id, &op)
	// The fixture handles /ask without starting a turn. Only the plain
	// confirmation may reach the native request, exactly once.
	require.That(t, op.OperationID == q.OperationID && op.State == "completed" && op.Seq == 8, op)
	replies := panelResponses(t, f.root)
	require.That(t, len(replies) == 1 && replies[0]["id"] == "fixture-dialog" && replies[0]["confirmed"] == true, replies)
}

// A controlled responder lets native withdrawal and the next request arrive
// before the explicit reply completes, including a failed trust attempt.
func TestDirectoryTrustInFlight(t *testing.T) {
	cwd := t.TempDir()
	fb := newDialogBackendKind("test", "codex")
	f := dialogFixture(t, cwd, driver.Instance{ID: "test", Kind: "codex", Driver: fb, Health: driver.Ready})
	w := recoveryPeer(t, f)
	h, writer := fb.openTrustSession(w, cwd, "trust")
	emit := func(kind driver.EventKind, id string, eligible bool) {
		t.Helper()
		d := driver.Dialog{ID: id, Title: id, Method: "confirm", CanApproveOnce: eligible}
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
		a := fb.takeAnswer(t, "no native answer", id)
		require.That(t, a.ID == id && a.ApproveOnce && !a.Cancelled && a.Confirmed == nil && a.Value == nil, a)
	}
	emit(driver.ApprovalRequested, "first", true)
	for _, step := range []struct {
		current, next string
		err           error
	}{{"first", "second", driver.ErrDeliveryUnknown}, {"second", "third", nil}} {
		d := dialog(step.current)
		id := w.send("session.dialog", proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, TrustDirectory: true})
		take(step.current)
		emit(driver.ApprovalEnded, step.current, true)
		emit(driver.ApprovalRequested, step.next, true)
		emit(driver.ApprovalRequested, "barrier", false)
		barrier := dialog("barrier")
		require.That(t, barrier.TrustDirectory == "", barrier)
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
	third := dialog("third")
	// A later successful grant triggers a pending scan. It must leave the
	// fallback with the user, not retry an answer that failed to write.
	writeJSON(t, filepath.Join(cwd, "state", proto.DaemonConfigFile), map[string]any{})
	emit(driver.ApprovalRequested, "fourth", true)
	pair := w.until(h, 2*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 2 })
	fourth := pair.Meta.Dialogs[0]
	if fourth.ID == third.ID {
		fourth = pair.Meta.Dialogs[1]
	}
	require.That(t, fourth.Title == "fourth", fourth)
	id := w.send("session.dialog", proto.DialogResponse{Session: h, Dialog: fourth.ID, BindingEpoch: &fourth.BindingEpoch, TrustDirectory: true})
	take("fourth")
	fb.results <- nil
	require.That(t, w.wait(id, nil) == nil, "second grant failed")
	require.That(t, dialog("third").ID == third.ID, "fallback was resubmitted")
}

// Trust also covers approvals of any type already shown on the same writer,
// but only after the explicit reply succeeds. Questions and claimed replies
// keep their own answer; nothing is answered twice.
func TestDirectoryTrustPendingApprovals(t *testing.T) {
	cwd := t.TempDir()
	fb := newDialogBackendKind("test", "codex")
	f := dialogFixture(t, cwd, driver.Instance{ID: "test", Kind: "codex", Driver: fb, Health: driver.Ready})
	w := recoveryPeer(t, f)
	h, writer := fb.openTrustSession(w, cwd, "pending")
	emit := func(d driver.Dialog) {
		t.Helper()
		require.NoError(t, fb.Emit(writer.Binding, driver.Event{Kind: driver.ApprovalRequested, TurnID: "turn", ItemID: d.ID, Dialog: &d}))
	}
	emit(driver.Dialog{ID: "cmd", Title: "cmd", Method: "confirm", ApprovalType: "commandExecution", CanApproveOnce: true})
	emit(driver.Dialog{ID: "net", Title: "net", Method: "select", Options: []string{"Decline", "Allow once", "Allow this host for this session"}, ApprovalType: "commandExecution", CanApproveOnce: true})
	emit(driver.Dialog{ID: "perm", Title: "perm", Method: "confirm", ApprovalType: "permissions", CanApproveOnce: true})
	emit(driver.Dialog{ID: "refused", Title: "refused", Method: "confirm", ApprovalType: "fileChange", CanApproveOnce: true})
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
	take := func() driver.Answer { return fb.takeAnswer(t, "no native answer") }
	quiet := func() {
		t.Helper()
		select {
		case a := <-fb.answers:
			t.Fatal("unexpected answer", a)
		case <-time.After(200 * time.Millisecond):
		}
	}
	trust := func(d proto.Dialog) uint64 {
		return w.send("session.dialog", proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, TrustDirectory: true})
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
	emit(driver.Dialog{ID: "expired", Title: "expired", Method: "confirm", ApprovalType: "permissions", CanApproveOnce: true, TimeoutMS: 50})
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
	require.That(t, q.TrustDirectory == "", q)
	quiet()
	id = w.send("session.dialog", proto.DialogResponse{Session: h, Dialog: q.ID, BindingEpoch: &q.BindingEpoch, Value: &q.Options[1]})
	a = take()
	require.That(t, a.ID == "ask" && a.Value != nil && *a.Value == "B" && !a.ApproveOnce, a)
	fb.results <- nil
	require.That(t, w.wait(id, nil) == nil, "answer failed")
	quiet()
}
