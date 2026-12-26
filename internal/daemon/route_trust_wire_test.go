//go:build linux

package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestCodexSessionTrustWire(t *testing.T) {
	e, events := notifyFixture(t)
	config := filepath.Join(e.cxHome, "fixture.json")
	writeJSON(t, config, map[string]any{
		"requests":        []string{"command", "command", "permissions", "file", "input"},
		"sessionApproval": "host", "pathPermissions": true, "choiceOptions": true,
	})
	o := callResult[proto.SessionOpened](e.w, "session.new", proto.SessionNewParams{Cwd: e.root, RouteID: e.cx})
	h := o.Session.Session
	e.w.snapshot(h)
	dialog := func(kind string) proto.Dialog {
		t.Helper()
		events.next(t, kind+".required")
		return e.w.singleRouteDialog(h, 2*time.Second)
	}
	trust := func(d proto.Dialog) proto.DialogResponse {
		return proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, TrustSession: true}
	}
	e.submit(h, e.cx, "one", "first turn", "accepted")
	d := dialog("approval")
	require.That(t, d.TrustSession && d.Method == "select" && len(d.Options) == 3, d)
	// A native host grant must not implicitly trust the session.
	e.w.call("session.dialog", proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Value: &d.Options[2]}, nil)
	d = dialog("approval")
	v := trust(d)
	// An unknown key alone (including legacy trustDirectory) is not an answer and must not grant trust.
	e.w.fails(proto.CodeBadRequest, "session.dialog", map[string]any{
		"session": h, "dialog": d.ID, "bindingEpoch": d.BindingEpoch, "trustDirectory": true,
	})
	// Duplicate/aliased keys and even null answer fields must not be
	// normalized into a session grant. The same request remains actionable.
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	for _, extra := range []string{
		`"trustSession":false`, `"TrustSession":false`, `"confirmed":false,"confirmed":null`,
		`"value":null`, `"cancelled":false`, `"trustDirectory":false`, `"dialog":"other"`,
	} {
		e.w.fails(proto.CodeBadRequest, "session.dialog", json.RawMessage("{"+extra+","+string(raw[1:])))
	}
	wrong := d.BindingEpoch + 1
	bad := v
	bad.BindingEpoch = &wrong
	e.w.fails(proto.CodeUnavailable, "session.dialog", bad)
	yes := true
	for _, bad := range []proto.DialogResponse{{Value: &d.Options[1]}, {Confirmed: &yes}, {Cancelled: true}} {
		bad.Session, bad.Dialog, bad.BindingEpoch, bad.TrustSession = h, d.ID, &d.BindingEpoch, true
		e.w.fails(proto.CodeBadRequest, "session.dialog", bad)
	}
	// Session trust is strictly in-memory and must not alter mogud.json.
	cfgPath := filepath.Join(e.root, "state", proto.DaemonConfigFile)
	beforeCfg, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	e.w.call("session.dialog", v, nil)
	e.w.fails(proto.CodeNotFound, "session.dialog", v)
	afterCfg, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	require.That(t, string(afterCfg) == string(beforeCfg), "session trust modified mogud.json")

	// Neither hidden approval should have produced a notification. The input
	// still needs a human choice, even though it is also a select dialog.
	q := dialog("input")
	require.That(t, !q.TrustSession && q.Method == "select" && len(q.Options) == 2, q)
	e.w.fails(proto.CodeBadRequest, "session.dialog", trust(q))
	e.w.call("session.dialog", proto.DialogResponse{Session: h, Dialog: q.ID, BindingEpoch: &q.BindingEpoch, Value: &q.Options[0]}, nil)
	events.next(t, "turn.completed")
	e.await(t, "one", "completed")
	require.That(t, e.cxCount(t, "command-session") == 1 && e.cxCount(t, "command-accepted") == 2 && e.cxCount(t, "permissions-accepted") == 1 && e.cxCount(t, "file-accepted") == 1 && e.cxCount(t, "invalid-answer") == 0, "wrong native trust payload")

	// A second client on the same session inherits session trust, even before the
	// turn ACK. Releasing the writer and continuing this logical session keeps
	// session trust active in the same daemon process.
	writeJSON(t, config, map[string]any{"requests": []string{"command"}, "localDecisions": true, "approvalBeforeAck": true})
	e.w = recoveryPeer(t, e.fixture)
	e.w.snapshot(h)
	e.submit(h, e.cx, "two", "second turn", "accepted")
	events.next(t, "turn.completed")
	e.await(t, "two", "completed")
	require.That(t, e.cxCount(t, "command-accepted") == 3 && e.cxCount(t, "command-session") == 1, "trusted reply was not one-time")
	e.w.call("session.close", proto.SessionCloseParams{Session: h}, nil)
	writeJSON(t, config, map[string]any{"requests": []string{"command"}, "localDecisions": true})
	e.submit(h, e.cx, "three", "new binding", "accepted")
	events.next(t, "turn.completed")
	e.await(t, "three", "completed")
	require.That(t, e.cxCount(t, "command-accepted") == 4 && e.cxCount(t, "unexpected-answer") == 0, "session trust did not survive writer reopen")

	// Another session in the exact same directory still prompts manually.
	other := callResult[proto.SessionOpened](e.w, "session.new", proto.SessionNewParams{Cwd: e.root, RouteID: e.cx})
	hOther := other.Session.Session
	e.w.snapshot(hOther)
	e.submit(hOther, e.cx, "four", "sibling manual", "accepted")
	events.next(t, "approval.required")
	fresh := e.w.singleRouteDialog(hOther, 2*time.Second)
	require.That(t, fresh.TrustSession && fresh.Method == "confirm", fresh)
	e.w.fails(proto.CodeNotFound, "session.dialog", v)
	e.w.call("session.dialog", proto.DialogResponse{Session: hOther, Dialog: fresh.ID, BindingEpoch: &fresh.BindingEpoch, TrustSession: true}, nil)
	events.next(t, "turn.completed")
	e.await(t, "four", "completed")
	require.That(t, e.cxCount(t, "command-accepted") == 5 && e.cxCount(t, "unexpected-answer") == 0, "wrong sibling answer")
}

// Session trust granted from any approval type covers every other supported type on
// the same session: file, managed network (one-time only), command and
// permissions. Ordinary questions are not approvals and stay manual.
func TestCodexSessionTrustAcrossTypes(t *testing.T) {
	e, events := notifyFixture(t)
	config := filepath.Join(e.cxHome, "fixture.json")
	for i, requests := range [][]string{
		{"file", "network", "command", "permissions"},
		{"network", "file", "permissions", "command"},
		{"permissions", "command", "network", "file"},
	} {
		start := requests[0]
		writeJSON(t, config, map[string]any{"requests": requests, "pathPermissions": true})
		o := callResult[proto.SessionOpened](e.w, "session.new", proto.SessionNewParams{Cwd: e.root, RouteID: e.cx})
		h := o.Session.Session
		e.w.snapshot(h)
		e.submit(h, e.cx, "op-"+start, "trust from "+start, "accepted")
		events.next(t, "approval.required")
		d := e.w.singleRouteDialog(h, 2*time.Second)
		// Without native acceptForSession the host approval is a one-time confirm.
		require.That(t, d.TrustSession && d.Method == "confirm" && len(d.Options) == 0, start, d)
		e.w.call("session.dialog", proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, TrustSession: true}, nil)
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
	o := callResult[proto.SessionOpened](w, "session.new", proto.SessionNewParams{Cwd: cwd, RouteID: preview.Routes[0].RouteID})
	w.snapshot(o.Session.Session)
	return o.Session.Session, <-fb.opened
}

func TestSessionTrustLifetimeAndConfigHierarchy(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "child")
	require.NoError(t, os.Mkdir(child, 0700))
	state := filepath.Join(root, "state")
	path := filepath.Join(state, proto.DaemonConfigFile)
	fb := newDialogBackendKind("test", "codex")
	cfg := routeWireConfig(t, root, driver.Instance{ID: "test", Kind: "codex", Driver: fb, Health: driver.Ready})
	cfg.ColdGrace = 50 * time.Millisecond
	f, stop := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	openNew := func(cwd, id string) (string, string, *dialogWriter) {
		t.Helper()
		preview := callResult[proto.ModelsPreviewResult](w, "models.preview", proto.ModelsPreviewParams{Cwd: cwd})
		o := callResult[proto.SessionOpened](w, "session.new", proto.SessionNewParams{Cwd: cwd, RouteID: preview.Routes[0].RouteID})
		w.snapshot(o.Session.Session)
		return o.Session.Session, o.Session.LogicalID, <-fb.opened
	}
	emitOn := func(writer *dialogWriter, id string) {
		t.Helper()
		d := driver.Dialog{ID: id, Title: id, Method: "confirm", CanApproveOnce: true}
		require.NoError(t, fb.Emit(writer.Binding, driver.Event{Kind: driver.ApprovalRequested, TurnID: "turn", ItemID: id, Dialog: &d}))
	}
	approved := func(id string) {
		t.Helper()
		a := fb.takeAnswer(t, "not approved", id)
		require.That(t, a.ID == id && a.ApproveOnce, a)
		fb.results <- nil
	}

	// Session trust is isolated to its logical session: a sibling in the same cwd stays manual.
	other, _, otherWriter := openNew(root, "sibling")
	emitOn(otherWriter, "pending")
	require.That(t, w.singleRouteDialog(other, 2*time.Second).TrustSession, "missing trustSession offer")
	h, logicalID, writer := openNew(root, "grant")
	emitOn(writer, "grant")
	d := w.singleRouteDialog(h, 2*time.Second)
	id := w.send("session.dialog", proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, TrustSession: true})
	approved("grant")
	require.That(t, w.wait(id, nil) == nil, "failed to grant session trust")
	select {
	case a := <-fb.answers:
		t.Fatal("session trust leaked to sibling session", a)
	case <-time.After(150 * time.Millisecond):
	}
	// Release the writer, unsubscribe so the cold handle retires, then reopen by logicalId:
	// session trust survives within the same daemon process.
	w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h, Force: true}, nil)
	w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: h}, nil)
	time.Sleep(150 * time.Millisecond)
	reopened := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logicalID})
	h2 := reopened.Session.Session
	require.That(t, h2 != h, "expected fresh handle after cold retirement")
	w.snapshot(h2)
	preview := callResult[proto.ModelsPreviewResult](w, "models.preview", proto.ModelsPreviewParams{Cwd: root})
	first := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{Session: h2, OperationID: "reopen-op", RouteID: preview.Routes[0].RouteID, Intent: "next", Text: "hi"})
	require.That(t, first.State == "accepted" && first.NativeReceipt != "", first)
	resumedWriter := <-fb.opened
	emitOn(resumedWriter, "after-retire")
	approved("after-retire")
	// Approval alone doesn't end the fake turn. An unresolved operation
	// would block the next submit on reconciliation, not session trust.
	require.NoError(t, fb.Emit(resumedWriter.Binding, driver.Event{Kind: driver.TurnEnded, TurnID: first.NativeReceipt, Outcome: driver.TurnCompleted}))
	w.waitCompleted(t, &first, "reopen-op", 2*time.Second, "after-retire completed")

	// Restarting the daemon resets in-memory session trust.
	stop()
	f, _ = recoveryDaemon(t, cfg)
	w = recoveryPeer(t, f)
	restarted := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logicalID})
	hAfterRestart := restarted.Session.Session
	w.snapshot(hAfterRestart)
	preview = callResult[proto.ModelsPreviewResult](w, "models.preview", proto.ModelsPreviewParams{Cwd: root})
	second := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{Session: hAfterRestart, OperationID: "restart-op", RouteID: preview.Routes[0].RouteID, Intent: "next", Text: "hi"})
	require.That(t, second.State == "accepted", second)
	afterRestartWriter := <-fb.opened
	emitOn(afterRestartWriter, "after-restart")
	require.That(t, w.singleRouteDialog(hAfterRestart, 2*time.Second).TrustSession, "session trust survived daemon restart")

	// Global trustedDirectories covers exact root, not child; global trustAll covers child and revokes live.
	writeJSON(t, path, map[string]any{"trustedDirectories": []string{root}})
	_, _, rootWriter := openNew(root, "cfg-root")
	emitOn(rootWriter, "cfg-root")
	approved("cfg-root")
	hChild, _, childWriter := openNew(child, "descendant")
	emitOn(childWriter, "descendant")
	require.That(t, w.singleRouteDialog(hChild, 2*time.Second).TrustSession, "descendant inherited directory trust")
	writeJSON(t, path, map[string]any{"trustAll": true})
	emitOn(childWriter, "global")
	approved("global")
	writeJSON(t, path, map[string]any{"trustAll": false})
	emitOn(childWriter, "revoked")
	require.That(t, w.until(hChild, 2*time.Second, func(s proto.Snapshot) bool {
		for _, dl := range s.Meta.Dialogs {
			if dl.Title == "revoked" && dl.TrustSession {
				return true
			}
		}
		return false
	}).Meta.Dialogs != nil, "global grant survived revocation")
}

func TestPiRejectsSessionTrust(t *testing.T) {
	f := setup(t, 0)
	w := f.connect(t)
	i := w.create()
	h := i.Session
	w.snapshot(h)
	q := w.submitParams(i, "/ask")
	id := w.send(proto.MethodSessionSubmit, q)
	d := w.singleRouteDialog(h, 2*time.Second)
	require.That(t, !d.TrustSession && d.Method == "confirm", d)
	yes := true
	v := proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, TrustSession: true}
	w.fails(proto.CodeBadRequest, proto.MethodSessionDialog, v)
	v.Confirmed = &yes
	w.fails(proto.CodeBadRequest, proto.MethodSessionDialog, v)
	v.TrustSession = false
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
func TestSessionTrustInFlight(t *testing.T) {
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
		id := w.send("session.dialog", proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, TrustSession: true})
		take(step.current)
		emit(driver.ApprovalEnded, step.current, true)
		emit(driver.ApprovalRequested, step.next, true)
		emit(driver.ApprovalRequested, "barrier", false)
		barrier := dialog("barrier")
		require.That(t, !barrier.TrustSession, barrier)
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
	// A later automatic approval on the trusted session must still leave the
	// fallback with the user, not retry an answer that failed to write.
	emit(driver.ApprovalRequested, "fourth", true)
	take("fourth")
	fb.results <- nil
	require.That(t, dialog("third").ID == third.ID, "fallback was resubmitted")
}

// Session trust also covers approvals of any type already shown on the same writer,
// but only after the explicit reply succeeds. Questions and claimed replies
// keep their own answer; nothing is answered twice.
func TestSessionTrustPendingApprovals(t *testing.T) {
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
	require.That(t, !q.TrustSession, q)
	quiet()
	id = w.send("session.dialog", proto.DialogResponse{Session: h, Dialog: q.ID, BindingEpoch: &q.BindingEpoch, Value: &q.Options[1]})
	a = take()
	require.That(t, a.ID == "ask" && a.Value != nil && *a.Value == "B" && !a.ApproveOnce, a)
	fb.results <- nil
	require.That(t, w.wait(id, nil) == nil, "answer failed")
	quiet()
}

type failCloseTrustBackend struct {
	*dialogBackend
	scope     string
	failClose atomic.Bool
}

type failCloseDialogWriter struct {
	*dialogWriter
	failClose *atomic.Bool
}

func (f *failCloseTrustBackend) DirectoryTrustScope(owner driver.Driver) string {
	if owner == f {
		return f.scope
	}
	return ""
}

func (f *failCloseTrustBackend) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := f.dialogBackend.Open(ctx, req)
	if err != nil {
		return b, err
	}
	return &failCloseDialogWriter{dialogWriter: b.(*dialogWriter), failClose: &f.failClose}, nil
}

func (w *failCloseDialogWriter) Close() error {
	if w.failClose.Swap(false) {
		return errors.New("cleanup stuck")
	}
	return w.dialogWriter.Close()
}

// Scene A: force-close fails with cleanup_pending (leaving cleanupFenced=true
// while releasing=false). A late Answer(nil) callback must NOT grant session
// trust, so after retry-close and reopen the new writer still prompts manually.
func TestSessionTrustRejectsLateGrantAfterFailedForceClose(t *testing.T) {
	root := t.TempDir()
	fb := &failCloseTrustBackend{dialogBackend: newDialogBackend("test", "codex"), scope: "codex"}
	fb.failClose.Store(true)
	cfg := routeWireConfig(t, root, driver.Instance{ID: "test", Kind: "codex", Driver: fb, Health: driver.Ready})
	cfg.ColdGrace = 50 * time.Millisecond
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)

	preview := callResult[proto.ModelsPreviewResult](w, "models.preview", proto.ModelsPreviewParams{Cwd: root})
	opened := callResult[proto.SessionOpened](w, "session.new", proto.SessionNewParams{
		Cwd: root, RouteID: preview.Routes[0].RouteID,
	})
	h, logicalID := opened.Session.Session, opened.Session.LogicalID
	w.snapshot(h)
	w1 := <-fb.opened

	// 1. Submit TrustSession and hold the native Answer in flight.
	d1 := driver.Dialog{ID: "d1", Title: "d1", Method: "confirm", CanApproveOnce: true}
	require.NoError(t, fb.Emit(w1.Binding, driver.Event{Kind: driver.ApprovalRequested, TurnID: "t1", ItemID: "d1", Dialog: &d1}))
	shown := w.singleRouteDialog(h, 2*time.Second)
	require.That(t, shown.TrustSession, shown)
	grantReq := w.send(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: shown.ID, BindingEpoch: &shown.BindingEpoch, TrustSession: true,
	})
	a1 := fb.takeAnswer(t, "in-flight trust answer", "d1")
	require.That(t, a1.ID == "d1" && a1.ApproveOnce, a1)

	// 2. Another client force-closes the session; Close() fails with cleanup_pending.
	w2 := recoveryPeer(t, f)
	closeErr := w2.wait(w2.send(proto.MethodSessionClose, proto.SessionCloseParams{Session: h, Force: true}), nil)
	require.That(t, closeErr != nil && closeErr.Code == proto.CodeUnavailable && closeErr.Reason == "cleanup_pending", closeErr)

	// 3. The late Answer(nil) completes after releasing=false (cleanupFenced=true):
	//    must return stale_binding and must NOT establish session trust.
	fb.results <- nil
	grantErr := w.wait(grantReq, nil)
	require.That(t, grantErr != nil && grantErr.Code == proto.CodeUnavailable && grantErr.Reason == "stale_binding", grantErr)

	// 4. Retry force-close succeeds, retire cold handle, reopen same logicalId,
	//    start a fresh writer, and confirm the next approval prompts manually.
	w2.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h, Force: true}, nil)
	w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: h}, nil)
	waitFor(t, 3*time.Second, "cold handle retirement", func() bool {
		re := callResult[proto.SessionOpened](w2, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logicalID})
		return re.Session.Session != h
	})
	reopened := callResult[proto.SessionOpened](w2, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logicalID})
	h2 := reopened.Session.Session
	w2.snapshot(h2)
	w2.send(proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h2, OperationID: "scene-a-reopen", RouteID: preview.Routes[0].RouteID, Intent: "next", Text: "hi",
	})
	wNext := <-fb.opened
	d2 := driver.Dialog{ID: "d2", Title: "d2", Method: "confirm", CanApproveOnce: true}
	require.NoError(t, fb.Emit(wNext.Binding, driver.Event{Kind: driver.ApprovalRequested, TurnID: "t2", ItemID: "d2", Dialog: &d2}))
	manual := w2.singleRouteDialog(h2, 2*time.Second)
	require.That(t, manual.Title == "d2" && manual.TrustSession, manual)
	select {
	case unexpected := <-fb.answers:
		t.Fatalf("stale failed force-close leaked session trust to reopened writer: %+v", unexpected)
	default:
	}
}
