//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestInboxColdWithoutForegroundTab(t *testing.T) {
	e := queueEdgeFixture(t)
	m := discoveredCodex(t, e)
	require.That(t, len(inboxItems(e.w)) == 0, "opening history created an inbox result")
	e.submitCompleted(t, m.Session, e.cx, "from-cli", "from cli")
	observer := e.connect(t)
	rows := awaitInbox(t, observer, "unread")
	require.That(t, len(rows) == 1 && rows[0].BackendID == "cx", rows)
	observer.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: m.LogicalID, Name: "active"}, nil)
	e.w.call(proto.MethodSessionClose, proto.SessionRef{Session: m.Session}, nil)
	waitFor(t, 3*time.Second, "retired result retains its version", func() bool {
		cold := inboxItems(observer)
		return len(cold) == 1 && cold[0].Session == "" && cold[0].Title == "active" && cold[0].Version == rows[0].Version
	})
	observer.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: m.LogicalID, Name: "renamed"}, nil)
	rows = inboxItems(observer)
	require.That(t, len(rows) == 1 && rows[0].Title == "renamed", rows)
}

func TestInboxDeletedResult(t *testing.T) {
	e := queueEdgeFixture(t)
	h := e.warmPi(t, "delete", "hello")
	r := awaitInbox(t, e.w, "unread")[0]
	e.w.call(proto.MethodSessionClose, proto.SessionRef{Session: h.Session}, nil)
	e.w.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: r.LogicalID}, nil)
	require.That(t, len(inboxItems(e.w)) == 0)
	e.w.fails(proto.CodeConflict, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: r.LogicalID, Version: r.Version})
}

func TestInboxRequestScoped(t *testing.T) {
	base := t.TempDir()
	cwd := filepath.Join(base, "work")
	require.NoError(t, os.MkdirAll(cwd, 0o700))
	start := func() (*wire, func()) {
		f, stop := startAgyFixture(t, filepath.Join(base, "state"), filepath.Join(base, ".gemini", "antigravity-cli"), cwd)
		return f.connect(t), stop
	}
	c, stop := start()
	pv := callResult[proto.ModelsPreviewResult](c, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	route := findRoute(t, pv.Routes, "agy", "gemini-4-neon")
	session := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{
		Cwd: cwd, RouteID: route.RouteID, Thinking: "high",
	}).Session.Session
	c.snapshot(session)
	send := func(text, state string) {
		t.Helper()
		callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
			Session: session, OperationID: text, RouteID: route.RouteID, Thinking: "high", Text: text,
		})
		waitOpState(t, c, text, func(s proto.OperationStatus) bool { return s.State == state })
	}
	send("sample", "completed")
	rows := awaitInbox(t, c, "unread")
	require.That(t, len(rows) == 1 && rows[0].Version != "", rows)
	send("crash", "unknown")
	waitFor(t, 3*time.Second, "request writer exit without delivery verdict", func() bool {
		rows = inboxItems(c)
		return len(rows) == 1 && rows[0].Kind == "error" && rows[0].Summary == "Agent exited during the turn"
	})

	exit := rows[0]
	stop()
	c, stop = start()
	status := callResult[proto.OperationStatus](c, proto.MethodOperationsGet, proto.OperationRef{OperationID: "crash"})
	require.That(t, status.State == "unknown" && status.Reason == "writer_closed", status)
	rows = inboxItems(c)
	require.That(t, len(rows) == 1 && rows[0].Version == exit.Version && rows[0].Kind == "error" && rows[0].Summary == exit.Summary, rows)
	mark := proto.InboxMarkParams{LogicalID: exit.LogicalID, Version: exit.Version}
	c.call(proto.MethodInboxMark, mark, nil)
	stop()
	c, stop = start()
	require.That(t, len(inboxItems(c)) == 0)
	c.fails(proto.CodeConflict, proto.MethodInboxMark, mark)
	mark.Unread = true
	c.call(proto.MethodInboxMark, mark, nil)
	rows = inboxItems(c)
	require.That(t, len(rows) == 1 && rows[0].Manual && rows[0].Version != "" && rows[0].Version != exit.Version &&
		rows[0].At == exit.At && rows[0].Kind == exit.Kind && rows[0].Summary == exit.Summary, rows)
	stop()
	c, _ = start()
	restored := inboxItems(c)
	require.That(t, len(restored) == 1 && restored[0] == rows[0], restored)
}

func TestInboxReplyInFlight(t *testing.T) {
	cwd := t.TempDir()
	fb := newDialogBackendKind("test", "codex")
	f := dialogFixture(t, cwd, driver.Instance{ID: "test", Kind: "codex", Driver: fb, Health: driver.Ready})
	w := recoveryPeer(t, f)
	h, writer := fb.openTrustSession(w, cwd, "trust")
	ask := func(id string) {
		d := driver.Dialog{ID: id, Title: id, Method: "confirm", CanApproveOnce: true}
		require.NoError(t, fb.Emit(writer.Binding, driver.Event{Kind: driver.ApprovalRequested, TurnID: "turn", ItemID: id, Dialog: &d}))
	}
	answer := func(d proto.Dialog, trust bool) uint64 {
		id := w.send(proto.MethodSessionDialog, proto.DialogResponse{
			Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, TrustSession: trust, Cancelled: !trust,
		})
		require.That(t, fb.takeAnswer(t, "expected manual reply").ID == d.Title)
		return id
	}
	ask("A")
	ask("B")
	ds := w.until(h, 2*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 2 }).Meta.Dialogs
	a := answer(ds[0], false)
	require.That(t, awaitInbox(t, w, "waiting")[0].Summary == "B")
	fb.results <- nil
	require.That(t, w.wait(a, nil) == nil)
	b := answer(ds[1], false)
	require.That(t, awaitInbox(t, w, "waiting")[0].Summary == "")
	fb.results <- nil
	require.That(t, w.wait(b, nil) == nil && len(inboxItems(w)) == 0, "resolved hidden claim remained a task")

	ask("C")
	ask("D")
	ds = w.until(h, 2*time.Second, func(s proto.Snapshot) bool {
		return len(s.Meta.Dialogs) == 2 && s.Meta.Dialogs[0].Title == "C"
	}).Meta.Dialogs
	c := answer(ds[0], true)
	require.That(t, awaitInbox(t, w, "waiting")[0].Summary == "D")
	fb.results <- nil
	require.That(t, w.wait(c, nil) == nil)
	// D was once visible, but the trust grant now handles it automatically.
	require.That(t, fb.takeAnswer(t, "expected automatic grant").ID == "D")
	require.That(t, len(inboxItems(w)) == 0, "automatic answer remained a task")
	fb.results <- nil
}

func TestInboxExitBeforeReceipt(t *testing.T) {
	for _, first := range []string{"binding-error", "unknown", "settled", "settled-unknown"} {
		t.Run(first, func(t *testing.T) {
			e, m := controllerPi(t)
			p := recoveryPeer(t, e.fixture)
			in := localInput(m, e.pi, "lost", "/controller-before-ack")
			id := p.send(proto.MethodSessionSubmit, in)
			e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Name == "draft sent" })
			ref := e.piControlRef(t)
			ended := first == "settled" || first == "settled-unknown"
			if ended {
				e.control(t, ref, `{"type":"agent_settled"}`)
			}
			if first == "settled" {
				e.control(t, ref, `{"type":"fixture_exit"}`)
			} else if first == "binding-error" {
				e.control(t, ref, `{"type":"session_info_changed","name":42}`)
			} else {
				e.control(t, ref, `{"type":"fixture_prompt_response","success":true,"data":{"disposition":"queued"}}`)
			}
			var op proto.OperationStatus
			p.mustWait(id, &op)
			require.That(t, op.State == "unknown" && len(inboxItems(e.w)) == 0, op)
			if first != "settled" {
				e.control(t, ref, `{"type":"fixture_exit"}`)
			}
			e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseFailed })
			rows := inboxItems(e.w)
			if ended {
				require.That(t, len(rows) == 0, rows)
			} else {
				require.That(t, len(rows) == 1 && rows[0].Kind == "error" && rows[0].Summary == "Agent exited during the turn", rows)
			}
			require.That(t, e.op(in.OperationID) == op)
			e.requirePiDelivery(t, []string{in.Text})
		})
	}
}

func TestInboxBindingErrorIsNotExit(t *testing.T) {
	e, m := controllerPi(t)
	e.submit(m.Session, e.pi, "run", "/controller-hold", "accepted")
	e.control(t, e.piControlRef(t), `{"type":"session_info_changed","name":42}`,
		`{"type":"fixture_marker","name":"still live"}`)
	s := e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Name == "still live" })
	require.That(t, s.Meta.Phase == proto.PhaseLive && e.op("run").Reason == "terminal_unknown", s.Meta)
	require.That(t, len(inboxItems(e.w)) == 0, "recoverable binding error advertised as an exit")
}

func TestInboxQuestionAndExit(t *testing.T) {
	e := queueEdgeFixture(t)
	h := e.warmPi(t, "warmup", "hello")
	e.submit(h.Session, e.pi, "real", "/fixture-hold", "accepted")
	ref := e.piControlRef(t)
	e.control(t, ref, `{"type":"extension_ui_request","id":"approval","method":"confirm","title":"Continue?"}`)
	s := e.w.until(h.Session, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 })
	rows := inboxItems(e.w)
	require.That(t, len(rows) == 1 && rows[0].Kind == "waiting" && rows[0].Summary == "Continue?", rows)
	edgeAnswer(e.w, h.Session, s.Meta.Dialogs[0])
	awaitInbox(t, e.w, "working")
	e.control(t, ref,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"short progress"}]}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"`+strings.Repeat("x", 8193)+`"}]}}`,
		`{"type":"agent_settled"}`)
	e.await(t, "real", "completed")
	rows = awaitInbox(t, e.w, "unread")
	require.That(t, rows[0].Summary == "", "oversized final must not expose earlier progress")
	e.submit(h.Session, e.pi, "lost", "/fixture-hold", "accepted")
	rows = inboxItems(e.w)
	require.That(t, len(rows) == 1 && rows[0].Kind == "working" && rows[0].Summary == "", rows)
	e.control(t, ref, `{"type":"fixture_exit"}`)
	e.w.until(h.Session, 5*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseFailed })
	rows = inboxItems(e.w)
	require.That(t, len(rows) == 1 && rows[0].Kind == "error" && rows[0].Session == "" && rows[0].Summary == "Agent exited during the turn", rows)
}

func TestInboxHandledKeepsPriorResult(t *testing.T) {
	e := queueEdgeFixture(t)
	h := e.warmPi(t, "warmup", "hello")
	prior := awaitInbox(t, e.w, "unread")[0]
	e.submit(h.Session, e.pi, "handled", "/fixture-handled", "completed")
	got := awaitInbox(t, e.w, "unread")[0]
	require.That(t, prior.Version == got.Version && prior.Summary == got.Summary, prior, got)
}

func TestInboxFailureAndCancellation(t *testing.T) {
	e := queueEdgeFixture(t)
	h := e.warmPi(t, "warmup", "hello")
	e.submit(h.Session, e.pi, "error", "/fixture-hold", "accepted")
	e.control(t, e.piControlRef(t),
		`{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"private diagnostic","content":[]}}`,
		`{"type":"agent_settled"}`)
	e.await(t, "error", "failed")
	rows := awaitInbox(t, e.w, "error")
	require.That(t, len(rows) == 1 && rows[0].Kind == "error" && rows[0].Summary == "Turn failed", rows)
	e.submit(h.Session, e.pi, "abort", "/fixture-hold", "accepted")
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: h.Session}, nil)
	e.await(t, "abort", "failed")
	e.w.until(h.Session, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy && !s.Meta.Working.Active })
	require.That(t, len(inboxItems(e.w)) == 0, "cancellation is not a failed task")
}

func TestInboxMarksAndRecovery(t *testing.T) {
	e := queueEdgeFixture(t)
	a, b := e.w, e.connect(t)
	require.That(t, len(inboxItems(a)) == 0)
	s := e.newEdgeSession(e.pi, "inbox")
	e.submitCompleted(t, s.Session, e.pi, "first", "warm")
	a.until(s.Session, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Source != "" && !s.Meta.Working.Active
	})
	rows := awaitInbox(t, b, "unread")
	require.That(t, len(rows) == 1 && rows[0].LogicalID != "" && rows[0].Session == s.Session, rows)
	r := rows[0]
	require.That(t, r.Version != "" && r.At != 0 && r.Kind == "unread" && r.BackendID == "pi", r)
	mark := proto.InboxMarkParams{LogicalID: r.LogicalID, Version: r.Version}
	undo := mark
	undo.Unread = true
	a.fails(proto.CodeBadRequest, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: r.LogicalID})
	b.fails(proto.CodeConflict, proto.MethodInboxMark, undo)
	id1, id2 := a.send(proto.MethodInboxMark, mark), b.send(proto.MethodInboxMark, mark)
	var ack map[string]any
	err1, err2 := a.wait(id1, &ack), b.wait(id2, &ack)
	require.That(t, (err1 == nil && err2 != nil && err2.Code == proto.CodeConflict) ||
		(err2 == nil && err1 != nil && err1.Code == proto.CodeConflict), err1, err2)
	require.That(t, ack != nil && len(ack) == 0, ack)
	require.That(t, len(inboxItems(a)) == 0 && len(inboxItems(b)) == 0)
	ack = nil
	b.call(proto.MethodInboxMark, undo, &ack)
	require.That(t, ack != nil && len(ack) == 0, ack)
	rows = inboxItems(a)
	require.That(t, len(rows) == 1 && rows[0].Manual && rows[0].Version != "" && rows[0].Version != mark.Version && rows[0].At == r.At, rows)
	a.fails(proto.CodeConflict, proto.MethodInboxMark, mark)
	b.fails(proto.CodeConflict, proto.MethodInboxMark, undo)
	peerRows := inboxItems(b)
	require.That(t, len(peerRows) == 1 && peerRows[0] == rows[0], peerRows)
	mark.Version = rows[0].Version
	e.submitCompleted(t, s.Session, e.pi, "second", "again")
	b.fails(proto.CodeConflict, proto.MethodInboxMark, mark)
	later := awaitInbox(t, a, "unread")[0]
	require.That(t, !later.Manual && later.Version != mark.Version, later)
	e.stop()
	restartEdge(t, &e)
	rows = inboxItems(e.w)
	require.That(t, len(rows) == 1 && rows[0].LogicalID == r.LogicalID &&
		rows[0].Session == "" && rows[0].Title == "Session "+r.LogicalID[:8] && rows[0].Kind == "unread" && rows[0].Version != mark.Version, rows)
	e.w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: r.LogicalID}, nil)
	require.That(t, len(inboxItems(e.w)) == 0)
	mark.Version = rows[0].Version
	e.w.fails(proto.CodeConflict, proto.MethodInboxMark, mark)
	e.w.call(proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: r.LogicalID}, nil)
	restored := inboxItems(e.w)
	require.That(t, len(restored) == 1 && restored[0].Version == mark.Version, restored)
	e.w.call(proto.MethodInboxMark, mark, nil)
	e.w.fails(proto.CodeConflict, proto.MethodInboxMark, undo)
	e.w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: r.LogicalID}, nil)
	undo.Version = mark.Version
	e.w.fails(proto.CodeConflict, proto.MethodInboxMark, undo)
	e.w.call(proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: r.LogicalID}, nil)
	e.stop()
	restartEdge(t, &e)
	require.That(t, len(inboxItems(e.w)) == 0)
	e.w.fails(proto.CodeConflict, proto.MethodInboxMark, mark)
}
