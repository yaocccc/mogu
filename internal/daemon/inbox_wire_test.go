//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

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
	require.That(t, len(rows) == 1 && rows[0].Summary == "fixture answer" && rows[0].BackendID == "cx", rows)
	e.w.call(proto.MethodSessionClose, proto.SessionRef{Session: m.Session}, nil)
	waitFor(t, 3*time.Second, "retired result retains its summary", func() bool {
		cold := inboxItems(observer)
		return len(cold) == 1 && cold[0].Session == "" && cold[0].Version == rows[0].Version && cold[0].Summary == "fixture answer"
	})
	observer.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: m.LogicalID, Name: "renamed"}, nil)
	rows = inboxItems(observer)
	require.That(t, len(rows) == 1 && rows[0].Title == "renamed" && rows[0].Summary == "fixture answer", rows)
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
	require.That(t, len(rows) == 1 && rows[0].Summary == "reply:gemini-4-neon:high:sample", rows)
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
	read := callResult[proto.InboxItem](c, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: exit.LogicalID, Version: exit.Version, Read: true})
	stop()
	c, _ = start()
	require.That(t, len(inboxItems(c)) == 0)
	undo := callResult[proto.InboxItem](c, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: exit.LogicalID, Version: read.Version})
	require.That(t, !undo.Read && undo.Kind == "error" && undo.Summary == exit.Summary, undo)
}

func TestInboxQuestionFinalAndExit(t *testing.T) {
	e := queueEdgeFixture(t)
	h := e.warmPi(t, "warmup", "hello")
	e.submit(h.Session, e.pi, "real", "/fixture-hold", "accepted")
	ref := e.piControlRef(t)
	e.control(t, ref, `{"type":"extension_ui_request","id":"approval","method":"confirm","title":"Continue?"}`)
	s := e.w.until(h.Session, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 })
	rows := inboxItems(e.w)
	require.That(t, len(rows) == 1 && rows[0].Kind == "waiting" && rows[0].Summary == "Continue?", rows)
	edgeAnswer(e.w, h.Session, s.Meta.Dialogs[0])
	e.control(t, ref,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"internal"},{"type":"text","text":"**finished**\nnow"}]}}`,
		`{"type":"agent_settled"}`)
	e.await(t, "real", "completed")
	rows = awaitInbox(t, e.w, "unread")
	require.That(t, len(rows) == 1 && rows[0].Kind == "unread" && rows[0].Summary == "finished now", rows)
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

func TestInboxFailureUsesPublicDiagnostic(t *testing.T) {
	e := queueEdgeFixture(t)
	h := e.warmPi(t, "warmup", "hello")
	e.submit(h.Session, e.pi, "error", "/fixture-hold", "accepted")
	e.control(t, e.piControlRef(t),
		`{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"private diagnostic","content":[]}}`,
		`{"type":"agent_settled"}`)
	e.await(t, "error", "failed")
	rows := awaitInbox(t, e.w, "error")
	require.That(t, len(rows) == 1 && rows[0].Kind == "error" && rows[0].Summary == publicFailure, rows)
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
	s := e.newEdgeSession(e.pi, "preview")
	e.submitCompleted(t, s.Session, e.pi, "first", "warm")
	a.until(s.Session, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Source != "" && !s.Meta.Working.Active
	})
	rows := awaitInbox(t, b, "unread")
	require.That(t, len(rows) == 1 && rows[0].LogicalID != "" && rows[0].Session == s.Session, rows)
	r := rows[0]
	require.That(t, r.Version != "" && r.At != 0 && r.Kind == "unread" && r.BackendID == "pi", r)
	mark := proto.InboxMarkParams{LogicalID: r.LogicalID, Version: r.Version, Read: true}
	id1, id2 := a.send(proto.MethodInboxMark, mark), b.send(proto.MethodInboxMark, mark)
	var ack proto.InboxItem
	err1, err2 := a.wait(id1, &ack), b.wait(id2, &ack)
	require.That(t, (err1 == nil && err2 != nil && err2.Code == proto.CodeConflict) ||
		(err2 == nil && err1 != nil && err1.Code == proto.CodeConflict), err1, err2)
	require.That(t, ack.Read && ack.Version != "" && ack.Version != mark.Version)
	require.That(t, len(inboxItems(a)) == 0 && len(inboxItems(b)) == 0)
	mark.Read, mark.Version = false, ack.Version
	again := callResult[proto.InboxItem](b, proto.MethodInboxMark, mark)
	require.That(t, !again.Read && again.Version != mark.Version)
	require.That(t, len(inboxItems(a)) == 1)
	e.submitCompleted(t, s.Session, e.pi, "second", "again")
	mark.Version, mark.Read = again.Version, true
	b.fails(proto.CodeConflict, proto.MethodInboxMark, mark)
	e.stop()
	restartEdge(t, &e)
	rows = inboxItems(e.w)
	require.That(t, len(rows) == 1 && rows[0].LogicalID == r.LogicalID &&
		rows[0].Session == "" && rows[0].Kind == "unread" && rows[0].Version != mark.Version, rows)
	e.w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: r.LogicalID}, nil)
	require.That(t, len(inboxItems(e.w)) == 0)
	e.w.call(proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: r.LogicalID}, nil)
	require.That(t, len(inboxItems(e.w)) == 1)
	mark.Version = rows[0].Version
	read := callResult[proto.InboxItem](e.w, proto.MethodInboxMark, mark)
	e.stop()
	restartEdge(t, &e)
	require.That(t, len(inboxItems(e.w)) == 0)
	mark.Read, mark.Version = false, read.Version
	e.w.call(proto.MethodInboxMark, mark, nil)
	require.That(t, len(inboxItems(e.w)) == 1)
}
