//go:build linux

package daemon_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func localInput(m proto.SessionMeta, route, id, text string) proto.SubmitParams {
	return proto.SubmitParams{Session: m.Session, ExpectedSelectionVersion: &m.SelectionVersion, LocalRoute: true, RouteID: route, OperationID: id, Intent: "next", Text: text}
}
func (e edgeFixture) local(v proto.SubmitParams) proto.OperationStatus {
	e.w.t.Helper()
	return callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, v)
}

func TestNativeHandoffIndependentHistory(t *testing.T) {
	e := queueEdgeFixture(t)
	pi, cx := e.cfg.BackendConfigs[0], e.cfg.BackendConfigs[1]
	// warmPi returns the initial draft. A completed operation can precede
	// the snapshot that confirms Pi's identity and publishes its owner.
	published := func(m proto.SessionMeta) proto.SessionMeta {
		return e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
			return s.Meta.Source == pi.ID
		}).Meta
	}
	a := published(e.warmPi(t, "warm", "original task"))
	observer := recoveryPeer(t, e.fixture)
	before := observer.snapshot(a.Session)
	v := localInput(a, e.cx, "two", "check it")
	v.Images = []view.Image{{MimeType: "image/png", Data: journeyPNG}}
	op := e.local(v)
	require.That(t, op.State == "accepted" && op.LogicalID == a.LogicalID && op.TargetLogicalID != "" && op.TargetLogicalID != a.LogicalID, op)
	e.await(t, "two", "completed")
	files := edgeFileSet(t, filepath.Join(e.cxHome, "fixture-threads"))
	require.That(t, len(files) == 1, files)
	body, readErr := os.ReadFile(files[0])
	require.That(t, readErr == nil && strings.Contains(string(body), "data:image/png;base64,"+journeyPNG), "missing current attachment", readErr)
	b := coldEdge(t, e, op.TargetLogicalID)
	require.That(t, b.Source == "cx" && b.Session != a.Session, b)
	same := e.local(localInput(b, e.cx, "three", "follow up"))
	require.That(t, same.TargetLogicalID == "" && same.LogicalID == b.LogicalID, same)
	e.await(t, "three", "completed")
	back := e.local(localInput(b, e.pi, "four", "continue here"))
	require.That(t, back.State == "accepted" && back.TargetLogicalID != "" && back.TargetLogicalID != a.LogicalID, back)
	e.await(t, "four", "completed")
	c := published(coldEdge(t, e, back.TargetLogicalID))
	require.That(t, c.NativeID != a.NativeID && c.Source == "pi", c)
	after := observer.snapshot(a.Session)
	require.That(t, after.Meta.Source == "pi" && before.Meta.SelectedRoute == after.Meta.SelectedRoute && len(after.Items) == 2 && after.Items[0].Text == "original task", after.Meta)
	_, calls := e.piCalls(t)
	require.That(t, len(calls) == 2 && strings.Count(calls[1], "# Conversation Handoff") == 1 && strings.Contains(calls[1], "original task") && strings.Contains(calls[1], "follow up") && !strings.Contains(calls[1], journeyPNG) && strings.HasSuffix(calls[1], "continue here"), calls)
	require.That(t, e.cxCount(t, "turn/start") == 2 && e.cxCount(t, "create") == 1, "duplicate native send")
	e.stop()
	index, err := catalog.Open(e.cfg.StateDir, backend.IndexFormat())
	require.NoError(t, err)
	for _, want := range []struct {
		meta     proto.SessionMeta
		instance daemon.BackendConfig
	}{{a, pi}, {b, cx}, {c, pi}} {
		ms, err := index.Members(t.Context(), want.meta.LogicalID)
		require.That(t, err == nil && len(ms) == 1 && ms[0].Instance == want.instance.ID &&
			ms[0].Key.Kind == want.instance.Driver && ms[0].Key.ID == want.meta.NativeID, ms, err, want.meta)
	}
	require.NoError(t, index.Close())
	restartEdge(t, &e)
	summary := discoveryWait(t, e.w, func(l proto.SessionsListResult) bool { return len(l.Sessions) == 3 })
	for _, row := range summary.Sessions {
		require.That(t, row.Cwd == e.root && row.Source != "mixed", row)
	}
	a = coldEdge(t, e, a.LogicalID)
	v.Session = a.Session
	replay := e.local(v)
	require.That(t, replay.State == "completed" && replay.TargetLogicalID == b.LogicalID && e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == 2, replay)
	v.Text = "conflict"
	e.w.fails(proto.CodeConflict, proto.MethodSessionSubmit, v)
	b = coldEdge(t, e, b.LogicalID)
	snap := e.w.snapshot(b.Session)
	require.That(t, len(snap.Items) == 4 && strings.HasPrefix(snap.Items[0].Text, "# Conversation Handoff") && snap.Items[2].Text == "follow up", snap.Items)
	for _, r := range summary.Sessions {
		if r.LogicalID == b.LogicalID {
			e.w.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: r.LogicalID, DeleteAll: r.DeleteAll}, nil)
		}
	}
	c = coldEdge(t, e, c.LogicalID)
	require.That(t, len(e.w.snapshot(c.Session).Items) == 2, "independent history")
	for _, m := range []proto.SessionMeta{a, c} {
		id := "resume-" + m.LogicalID
		e.local(localInput(m, e.pi, id, "still here"))
		e.await(t, id, "completed")
	}
}

func TestNativeHandoffQueue(t *testing.T) {
	e := queueEdgeFixture(t)
	m := e.warmPi(t, "warm", "original")
	e.submit(m.Session, e.pi, "held", "/fixture-hold", m.SelectionVersion, "accepted")
	e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Busy })
	for _, id := range []string{"cancel", "first", "second"} {
		op := e.local(localInput(m, e.cx, id, id))
		require.That(t, op.State == "queued", op)
	}
	require.That(t, e.local(localInput(m, e.pi, "local", "local")).State == "queued", "source input not queued")
	e.w.call(proto.MethodSessionCancelPending, proto.OperationRef{Session: m.Session, OperationID: "cancel"}, nil)
	require.That(t, e.cxCount(t, "create") == 0, "premature create")
	ref := e.piControlRef(t)
	e.control(t, ref, `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"late reply"}]}}`)
	e.control(t, ref, `{"type":"agent_settled"}`)
	one := e.await(t, "first", "completed")
	two := e.await(t, "second", "completed")
	require.That(t, e.await(t, "local", "completed").TargetLogicalID == "", "source input redirected")
	require.That(t, one.TargetLogicalID != "" && one.TargetLogicalID == two.TargetLogicalID && e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == 2 && e.op("cancel").State == "cancelled", one, two)
	files := edgeFileSet(t, filepath.Join(e.cxHome, "fixture-threads"))
	raw, err := os.ReadFile(files[0])
	require.NoError(t, err)
	require.That(t, strings.Count(string(raw), "# Conversation Handoff") == 1 && strings.Contains(string(raw), "late reply") && strings.Contains(string(raw), "second"), "unexpected handoff count or contents")
	require.That(t, !slices.ContainsFunc(e.w.snapshot(m.Session).Meta.PendingOperations, func(o proto.OperationStatus) bool { return o.OperationID == "first" || o.OperationID == "second" }), "source retained pending target")
}

type heldHandoffOpen struct {
	*drivertest.Fake
	release <-chan struct{}
}

func (d heldHandoffOpen) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := d.Fake.Open(ctx, req)
	if err == nil {
		select {
		case <-d.release:
		case <-ctx.Done():
			_ = b.Close()
			return nil, ctx.Err()
		}
	}
	return b, err
}

func gatedHandoff(t *testing.T, stage string) (edgeFixture, proto.SessionMeta, *drivertest.Fake, context.CancelFunc) {
	t.Helper()
	fake := func(id string) *drivertest.Fake {
		return drivertest.New(drivertest.Config{Namespace: id, ContextBytes: 65536, Models: []driver.Model{{Provider: "p", ID: id}}})
	}
	dst := fake("dst")
	target := driver.Instance{ID: "dst", Kind: "fake", Health: driver.Ready, Driver: dst}
	gate, release := context.WithCancel(t.Context())
	t.Cleanup(release)
	if stage == "create" {
		target.Driver = heldHandoffOpen{dst, gate.Done()}
	} else {
		dst.Plan("first", drivertest.Script{AfterAccept: drivertest.Gate{Release: gate.Done()}})
	}
	reg, err := driver.NewRegistry(driver.Instance{ID: "src", Kind: "fake", Health: driver.Ready, Driver: fake("src")}, target)
	require.NoError(t, err)
	root := t.TempDir()
	f, _ := recoveryDaemon(t, daemon.Config{Cwd: root, StateDir: filepath.Join(root, "state"), Backends: reg, Token: "secret", NoPlanUsage: true})
	w := recoveryPeer(t, f)
	e := edgeFixture{fixture: f, w: w}
	routes := w.routesByBackend(root)
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{Cwd: root, RouteID: routes["src"], CreationID: "source"})
	m := w.snapshot(opened.Session.Session).Meta
	e.cx = routes["dst"]
	return e, m, dst, release
}

func TestNativeHandoffDestinationCapacity(t *testing.T) {
	for _, tc := range []struct {
		name     string
		existing int
		body     string
		fits     bool
	}{
		{"exact count", 6, "small", true},
		{"over count", 7, "small", false},
		{"over bytes", 1, strings.Repeat("x", 8<<20), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, m, dst, release := gatedHandoff(t, "ack")
			w := e.w
			first := w.send(proto.MethodSessionSubmit, localInput(m, e.cx, "first", "first"))
			waitFor(t, 3*time.Second, "native acceptance", func() bool { return dst.Counts().AcceptedTurns == 1 })
			target := coldEdge(t, e, e.op("first").TargetLogicalID)
			for i := range tc.existing {
				require.That(t, e.local(localInput(target, e.cx, "target-"+strconv.Itoa(i), tc.body)).State == "queued")
			}
			for _, id := range []string{"second", "third"} {
				body := id
				if id == "second" {
					body = tc.body
				}
				require.That(t, e.local(localInput(m, e.cx, id, body)).State == "queued")
			}
			release()
			var receipt proto.OperationStatus
			w.mustWait(first, &receipt)
			require.That(t, receipt.State == "accepted" && receipt.TargetLogicalID == target.LogicalID, receipt)
			source, dest := w.snapshot(m.Session).Meta, w.snapshot(target.Session).Meta
			wantTarget := ""
			if tc.fits {
				wantTarget = target.LogicalID
				require.That(t, len(source.QueuedPreviews) == 0 && len(dest.QueuedPreviews) == 8 && !source.QueuePaused)
			} else {
				require.Thatf(t, source.QueuePaused && len(source.QueuedPreviews) == 2 && len(dest.QueuedPreviews) == tc.existing, "source paused=%v queues=%d/%d", source.QueuePaused, len(source.QueuedPreviews), len(dest.QueuedPreviews))
			}
			for _, id := range []string{"second", "third"} {
				op := e.op(id)
				require.That(t, op.State == "queued" && op.TargetLogicalID == wantTarget, op)
				if !tc.fits {
					w.call(proto.MethodSessionCancelPending, proto.OperationRef{Session: m.Session, OperationID: id}, nil)
					require.That(t, e.op(id).State == "cancelled")
				}
			}
			require.That(t, dst.Counts().NativeSends == 1)
		})
	}
}

func TestNativeHandoffAbortDuringDispatch(t *testing.T) {
	for _, stage := range []string{"create", "ack"} {
		t.Run(stage, func(t *testing.T) {
			e, m, dst, release := gatedHandoff(t, stage)
			w := e.w
			input := func(id string) proto.SubmitParams { return localInput(m, e.cx, id, id) }
			first := w.send(proto.MethodSessionSubmit, input("first"))
			waitFor(t, 3*time.Second, stage, func() bool {
				return stage == "create" && dst.Counts().Created == 1 || stage == "ack" && dst.Counts().AcceptedTurns == 1
			})
			for _, id := range []string{"cancel", "resume"} {
				require.That(t, e.local(input(id)).State == "queued", id)
			}
			ref := proto.SessionRef{Session: m.Session}
			er := w.wait(w.send(proto.MethodSessionAbort, ref), nil)
			require.That(t, er != nil && er.Reason == "dispatch_pending", er)
			release()
			var op proto.OperationStatus
			w.mustWait(first, &op)
			if stage == "create" {
				require.That(t, op.State == "failed" && op.TargetLogicalID == "" && dst.Counts().NativeSends == 0, op)
			} else {
				require.That(t, op.State == "accepted" && op.TargetLogicalID != "" && dst.Counts().NativeSends == 1, op)
			}
			meta := w.snapshot(m.Session).Meta
			require.That(t, meta.QueuePaused && len(meta.PendingOperations) == 2, meta.PendingOperations)
			for _, q := range meta.PendingOperations {
				require.That(t, q.State == "queued" && q.TargetLogicalID == "", q)
			}
			w.call(proto.MethodSessionCancelPending, proto.OperationRef{Session: m.Session, OperationID: "cancel"}, nil)
			w.call(proto.MethodSessionResumePending, ref, nil)
			e.await(t, "resume", "accepted")
			replay := e.local(input("first"))
			require.That(t, replay.State == op.State && replay.TargetLogicalID == op.TargetLogicalID && e.op("cancel").State == "cancelled", replay)
			var sent []string
			for _, in := range dst.Dispatches() {
				sent = append(sent, in.OperationID)
			}
			want := []string{"resume"}
			if stage == "ack" {
				want = []string{"first", "resume"}
			}
			require.That(t, dst.Counts().Created == 2 && slices.Equal(sent, want), sent, dst.Counts())
		})
	}
}

func TestNativeHandoffSourcePause(t *testing.T) {
	for _, tc := range []struct {
		cause, state string
		turns        int
	}{
		{"rejectedOtherPeer", "failed", 0},
		{"lostTurnAck", "unknown", 1},
		{"cancelFailure", "failed", 0},
		{"redirectFailure", "completed", 1},
	} {
		t.Run(tc.cause, func(t *testing.T) {
			e := queueEdgeFixture(t)
			if tc.cause == "cancelFailure" {
				daemon.InstallReviewFault(e.s, "companion", "cancelled")
			}
			if tc.cause == "redirectFailure" {
				// Reject only the batch move, after the first operation has moved.
				db, err := sql.Open("sqlite", filepath.Join(e.cfg.StateDir, "sessions", "index.sqlite")+"?mode=rw&_pragma=busy_timeout(2000)")
				require.NoError(t, err)
				_, err = db.Exec(`CREATE TRIGGER reject_batch BEFORE INSERT ON native_dispatch
					WHEN NEW.operation_id='companion' BEGIN SELECT RAISE(ABORT, 'fixture'); END`)
				require.NoError(t, db.Close())
				require.NoError(t, err)
			}
			m := e.warmPi(t, "warm", "warm")
			e.submit(m.Session, e.pi, "held", "/fixture-hold", m.SelectionVersion, "accepted")
			if tc.state == "failed" {
				writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"unavailable": []string{"turn/start"}})
			} else if tc.state == "unknown" {
				writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"lostTurnAck": true})
			}
			first := localInput(m, e.cx, "first", "first")
			require.That(t, e.local(first).State == "queued", "first not queued")
			w := e.w
			if tc.cause == "rejectedOtherPeer" {
				w = recoveryPeer(t, e.fixture)
				w.snapshot(m.Session)
			}
			queue := func(route, id string) {
				op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, localInput(m, route, id, id))
				require.That(t, op.State == "queued", op)
			}
			queue(e.cx, "companion")
			if tc.cause != "cancelFailure" {
				queue(e.pi, "local")
			}
			pid, before := e.piCalls(t)
			e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)}, `{"type":"agent_settled"}`)
			op := e.await(t, "first", tc.state)
			e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.QueuePaused })
			if tc.cause == "cancelFailure" {
				queue(e.pi, "local") // The failed cancellation alone must keep the queue paused.
			}
			if tc.cause == "cancelFailure" || w != e.w {
				q := e.op("companion")
				require.That(t, q.State == "queued" && q.TargetLogicalID == "", q)
				w.call(proto.MethodSessionCancelPending, proto.OperationRef{Session: m.Session, OperationID: "companion"}, nil)
			}
			e.await(t, "companion", "cancelled")
			_, paused := e.piCalls(t)
			require.That(t, e.op("local").State == "queued" && slices.Equal(paused, before), paused)
			w.call(proto.MethodSessionResumePending, proto.SessionRef{Session: m.Session}, nil)
			e.await(t, "local", "completed")
			replay := e.local(first)
			_, after := e.piCalls(t)
			require.That(t, slices.Equal(after, append(before, "local")), after)
			require.That(t, op.TargetLogicalID != "" && replay.TargetLogicalID == op.TargetLogicalID && replay.State == op.State && e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == tc.turns, op, replay)
		})
	}
}

func TestNativeHandoffApprovalIsolation(t *testing.T) {
	e := queueEdgeFixture(t)
	m := e.warmPi(t, "warm", "task")
	other := recoveryPeer(t, e.fixture)
	other.snapshot(m.Session)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"approvalBeforeAck": true, "requests": []string{"command"}})
	v := localInput(m, e.cx, "blocked", "inspect")
	e.w.send(proto.MethodSessionSubmit, v)
	op := e.awaitTargetApproval(t, "blocked")
	require.That(t, op.TargetLogicalID != "" && op.LogicalID == m.LogicalID, op)
	m2 := coldEdge(t, e, op.TargetLogicalID)
	s := e.w.until(m2.Session, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 })
	require.That(t, len(other.snapshot(m.Session).Meta.Dialogs) == 0, "source received target dialog")
	// Drop the sender before the first acknowledgement. A replacement peer
	// locates the pending approval by receipt without creating a new thread.
	e.w.c.CloseNow()
	e.w = recoveryPeer(t, e.fixture)
	require.That(t, e.op("blocked").TargetLogicalID == m2.LogicalID, "lost target")
	q := coldEdge(t, e, m2.LogicalID)
	require.That(t, len(q.Dialogs) == 1 && s.Meta.Dialogs[0].ID == q.Dialogs[0].ID, q)
	edgeAnswer(e.w, m2.Session, q.Dialogs[0])
	e.await(t, "blocked", "completed")
	require.That(t, e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == 1, "duplicate prompt")
}

func TestNativeHandoffFailures(t *testing.T) {
	for _, method := range []string{"thread/start", "turn/start", "lostTurnAck"} {
		t.Run(method, func(t *testing.T) {
			e := queueEdgeFixture(t)
			a := e.warmPi(t, "warm", "task")
			conf := map[string]any{"unavailable": []string{method}}
			if method == "lostTurnAck" {
				conf = map[string]any{"lostTurnAck": true}
			}
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), conf)
			v := localInput(a, e.cx, "attempt", "request")
			first := e.local(v)
			again := e.local(v)
			require.That(t, first.State == again.State && first.TargetLogicalID == again.TargetLogicalID, first, again)
			switch method {
			case "thread/start":
				require.That(t, first.State == "failed" && first.TargetLogicalID == "" && e.cxCount(t, "create") == 0, first)
			case "turn/start":
				require.That(t, first.State == "failed" && first.TargetLogicalID != "" && e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == 0, first)
				writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{})
				b := coldEdge(t, e, first.TargetLogicalID)
				retry := localInput(b, e.cx, "retry", "fresh input")
				e.local(retry)
				done := e.await(t, "retry", "completed")
				require.That(t, done.LogicalID == first.TargetLogicalID && done.TargetLogicalID == "" && e.local(retry) == done && e.local(v) == first, done, first)
				require.That(t, e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == 1, "empty target not reusable")
			case "lostTurnAck":
				require.That(t, first.State == "unknown" && first.TargetLogicalID != "" && e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == 1, first)
			}
			e.local(localInput(a, e.pi, "original", "source still works"))
			e.await(t, "original", "completed")
		})
	}
}

// Kill the sandbox daemon at a durable ledger boundary or inside its fake Pi.
// The operation digest and external effects survive the entire process tree.
func TestNativeHandoffCrashReplay(t *testing.T) {
	runNativeHandoffCrashReplay(t, false)
	t.Run("controller", func(t *testing.T) { runNativeHandoffCrashReplay(t, true) })
}

func runNativeHandoffCrashReplay(t *testing.T, controller bool) {
	type cut struct {
		point, state               string
		creates, receives, effects int
		redirected                 bool
	}
	cuts := []cut{
		{"before_registration", "", 0, 0, 0, false},
		{"registered", "interrupted_unsent", 0, 0, 0, false},
		{"created_before_identity", "interrupted_unsent", 1, 0, 0, false},
		{"before_permit", "interrupted_unsent", 1, 0, 0, true},
		{"permitted", "unknown", 1, 0, 0, true},
		{"received_before_effect", "unknown", 1, 1, 0, true},
		{"native_accept_before_ack", "unknown", 1, 1, 1, true},
		{"ack_before_commit", "unknown", 1, 1, 1, true},
		{"committed", "accepted", 1, 1, 1, true},
		{"terminal_before_commit", "accepted", 1, 1, 1, true},
		{"completed", "completed", 1, 1, 1, true},
	}
	if controller {
		// Unlike a direct Pi draft, a controller target can commit a
		// native identity before Redirect and before the first prompt.
		cuts = append(cuts,
			cut{"creation_reserved", "interrupted_unsent", 0, 0, 0, false},
			cut{"identity_before_bind", "interrupted_unsent", 1, 0, 0, false},
			cut{"bound", "interrupted_unsent", 1, 0, 0, false},
		)
	}
	for _, tc := range cuts {
		t.Run(tc.point, func(t *testing.T) {
			root := crashRoot(t)
			p, w := startCrashProcess(t, root, tc.point, controller)
			route := crashPiRoute(t, w, root)
			row := singleDiscoveredRow(t, w)
			opened := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: row.LogicalID})
			v := localInput(w.snapshot(opened.Session.Session).Meta, route, crashSubmitID, "single effect")
			w.send(proto.MethodSessionSubmit, v)
			waitFor(t, 8*time.Second, tc.point, func() bool { b, _ := os.ReadFile(filepath.Join(root, "reached")); return string(b) == tc.point })
			p.stop(t, true)
			w.c.CloseNow()
			waitFor(t, 5*time.Second, "native exit", func() bool { return journal(t, root).exits == tc.creates })
			before := journal(t, root)
			require.That(t, before.creates == tc.creates && before.receives == tc.receives && before.effects == tc.effects, before)
			// Pi's prompt ACK correlates with the transport request, not
			// a native turn ID suitable for OperationStatus.NativeReceipt.
			require.That(t, (before.receivedID != "") == (tc.receives > 0), before)
			if tc.effects > 0 {
				require.That(t, before.receipt != "" && before.receivedID == before.receipt, before)
			}
			dst := inspectCrashDestination(t, root, row.LogicalID, before.native, "creating")
			switch {
			case controller && tc.redirected || tc.point == "bound":
				require.That(t, dst.key.ID != "", "missing binding", dst)
			case !controller && tc.effects == 1 && tc.point != "native_accept_before_ack":
				// Once the RPC peer can answer refreshes, confirmCreation
				// races receipt and terminal commits. Recovery must preserve
				// the exact binding or reservation observed here, before restart.
				require.That(t, dst.id != "", "missing destination", dst)
			case tc.creates == 1 || tc.point == "creation_reserved":
				require.That(t, dst.createID != "", "missing reservation", dst)
			default:
				require.That(t, dst == (crashDestination{}), "unexpected creation", dst)
			}
			q, restarted := startCrashProcess(t, root, "recovery", controller)
			ref := proto.OperationRef{OperationID: v.OperationID}
			var saved proto.OperationStatus
			if tc.state == "" {
				restarted.fails(proto.CodeNotFound, proto.MethodOperationsGet, ref)
			} else {
				restarted.call(proto.MethodOperationsGet, ref, &saved)
				target := ""
				if tc.redirected {
					target = dst.id
				}
				require.That(t, saved.OperationID == v.OperationID && saved.State == tc.state && saved.LogicalID == row.LogicalID && saved.RouteID == route &&
					saved.SelectionVersion == *v.ExpectedSelectionVersion && saved.TargetLogicalID != row.LogicalID &&
					saved.TargetLogicalID == target && saved.NativeReceipt == "", saved, dst)
				switch saved.State {
				case "accepted":
					require.That(t, saved.Reason == "terminal_unknown", saved)
				case "unknown", "interrupted_unsent":
					require.That(t, saved.Reason == "daemon_restarted", saved)
				}
			}
			source := callResult[proto.SessionOpened](restarted, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: row.LogicalID}).Session
			require.That(t, source.Session != v.Session && source.Phase == proto.PhaseCold && source.BindingEpoch == 0, source)
			require.That(t, strings.Contains(stringify(restarted.snapshot(source.Session).Items), "known source task"), "source history lost")
			require.That(t, journal(t, root) == before, "recovery or cold open dispatched")
			v.Session = source.Session
			replay := callResult[proto.OperationStatus](restarted, proto.MethodSessionSubmit, v)
			if tc.state == "" {
				// Only the request that never registered can execute on replay.
				require.That(t, replay.State == "accepted" && replay.TargetLogicalID != "", replay)
				restarted.waitCompleted(t, &saved, v.OperationID, 5*time.Second, "explicit first dispatch")
				require.That(t, saved.TargetLogicalID == replay.TargetLogicalID, saved, replay)
				target := callResult[proto.SessionOpened](restarted, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: saved.TargetLogicalID}).Session
				restarted.until(target.Session, 5*time.Second, func(s proto.Snapshot) bool {
					return s.Meta.Source == "pi" && s.Meta.NativeID == journal(t, root).native
				})
			} else {
				require.That(t, replay == saved, replay, saved)
			}
			require.That(t, callResult[proto.OperationStatus](restarted, proto.MethodSessionSubmit, v) == saved, saved)
			require.That(t, tc.state == "" || journal(t, root) == before, "original ID dispatched")
			retryUnsent := dst.key.ID != "" && saved.State == "interrupted_unsent"
			if dst.createID != "" {
				// The durable submit and even a prompt ACK are not a binding.
				// A cold daemon cannot adopt a dead process's private draft.
				id := restarted.send(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: dst.id})
				err := restarted.wait(id, nil)
				require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "identity_pending", err)
				require.That(t, callResult[proto.OperationStatus](restarted, proto.MethodSessionSubmit, v) == saved, saved)
			} else if retryUnsent || saved.State == "unknown" || saved.State == "accepted" {
				target := callResult[proto.SessionOpened](restarted, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: dst.id}).Session
				require.That(t, target.LogicalID == dst.id && target.Phase == proto.PhaseCold && target.BindingEpoch == 0, target)
				m := restarted.snapshot(target.Session).Meta
				retry := localInput(m, route, "explicit-retry", "fresh input")
				switch saved.State {
				case "interrupted_unsent":
					// Both before and after Redirect, only a fresh operation
					// on the bound destination may reuse its native identity.
					got := callResult[proto.OperationStatus](restarted, proto.MethodSessionSubmit, retry)
					require.That(t, got.State == "accepted" && got.LogicalID == dst.id && got.TargetLogicalID == "", got)
					restarted.waitCompleted(t, &got, retry.OperationID, 5*time.Second, "retry completed")
					require.That(t, callResult[proto.OperationStatus](restarted, proto.MethodSessionSubmit, retry) == got, got)
				case "unknown":
					restarted.fails(proto.CodeUnavailable, proto.MethodSessionSubmit, retry)
				case "accepted":
					// The fixture has no wall-clock terminal proof. An idle
					// reopen reconciles only the destination, never resends.
					got := callResult[proto.OperationStatus](restarted, proto.MethodSessionSubmit, v)
					want := saved
					want.State, want.Reason, want.Seq = "failed", "interrupted", got.Seq
					require.That(t, got == want && got.Seq > saved.Seq, got, saved)
					saved = got
				}
				require.That(t, callResult[proto.OperationStatus](restarted, proto.MethodSessionSubmit, v) == saved, saved)
			}
			restarted.c.CloseNow()
			q.stop(t, false)
			end := journal(t, root)
			got := inspectCrashDestination(t, root, row.LogicalID, end.native, "create_unknown")
			if tc.state == "" {
				require.That(t, got.key.ID != "" && saved.TargetLogicalID == got.id, saved, got)
			} else {
				require.That(t, got == dst, "recovery changed destination", got, dst)
			}
			if retryUnsent || tc.state == "" {
				require.That(t, end.creates == 1 && end.effects == 1 && end.receives == 1 && end.exits == before.exits+1 && end.receipt != "" &&
					end.receivedID == end.receipt && (before.native == "" || end.native == before.native), end)
			} else {
				require.That(t, end == before, "replay created or sent a second time", end, before)
			}
		})
	}
}

func TestNativeHandoffColdAndIndependentSubmitters(t *testing.T) {
	e := queueEdgeFixture(t)
	a := e.warmPi(t, "initial", "starting task")
	for range 4 {
		a.SelectionVersion = e.pick(a.Session, e.cx, a.SelectionVersion)
		a.SelectionVersion = e.pick(a.Session, e.pi, a.SelectionVersion)
	}
	e.submitCompleted(t, a.Session, e.pi, "same", "still here", a.SelectionVersion)
	require.That(t, starts(t, e.root) == 1 && e.cxCount(t, "create") == 0, "selection started a writer")
	e.stop()
	restartEdge(t, &e)
	cold := coldEdge(t, e, a.LogicalID)
	other := recoveryPeer(t, e.fixture)
	other.snapshot(cold.Session)
	// Simultaneous sends from different clients are independent conversations.
	// Both should reflect the same cold branch without resuming its writer.
	for _, w := range []*wire{e.w, other} {
		w.call(proto.MethodSessionModels, proto.SessionRef{Session: cold.Session}, nil)
	}
	one := e.w.send(proto.MethodSessionSubmit, localInput(cold, e.cx, "one", "first client"))
	two := other.send(proto.MethodSessionSubmit, localInput(cold, e.cx, "two", "second client"))
	for _, r := range []struct {
		w  *wire
		id uint64
	}{{e.w, one}, {other, two}} {
		r.w.mustWait(r.id, nil)
	}
	b := e.await(t, "one", "completed")
	c := e.await(t, "two", "completed")
	require.That(t, b.TargetLogicalID != "" && c.TargetLogicalID != "" && b.TargetLogicalID != c.TargetLogicalID, b, c)
	require.That(t, starts(t, e.root) == 1 && e.cxCount(t, "create") == 2 && e.cxCount(t, "turn/start") == 2, "unexpected writer or dispatch")
	for _, row := range []struct{ id, own, other string }{{b.TargetLogicalID, "first client", "second client"}, {c.TargetLogicalID, "second client", "first client"}} {
		m := coldEdge(t, e, row.id)
		e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool {
			if len(s.Items) != 2 {
				return false
			}
			body := s.Items[0].Text
			return strings.Contains(body, "starting task") && strings.Contains(body, "still here") && strings.HasSuffix(body, row.own) && !strings.Contains(body, row.other)
		})
	}
}

func TestNativeHandoffReconnectBeforeDispatch(t *testing.T) {
	e := queueEdgeFixture(t)
	m := e.warmPi(t, "warm", "task")
	e.submit(m.Session, e.pi, "hold", "/fixture-hold", m.SelectionVersion, "accepted")
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"approvalBeforeAck": true, "requests": []string{"command"}})
	require.That(t, e.local(localInput(m, e.cx, "approval", "inspect")).State == "queued", "expected queued input")
	e.w.c.CloseNow()
	e.w = recoveryPeer(t, e.fixture)
	coldEdge(t, e, m.LogicalID)
	require.That(t, e.op("approval").State == "queued", "premature handoff")
	e.settle(t)
	op := e.awaitTargetApproval(t, "approval")
	b := coldEdge(t, e, op.TargetLogicalID)
	s := e.w.until(b.Session, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 })
	edgeAnswer(e.w, b.Session, s.Meta.Dialogs[0])
	e.await(t, "approval", "completed")
	require.That(t, e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == 1, "duplicate prompt")
}

func (e edgeFixture) awaitTargetApproval(t *testing.T, id string) proto.OperationStatus {
	t.Helper()
	for n := 0; ; n++ {
		for n >= len(e.w.events) {
			e.w.read()
		}
		f := e.w.events[n]
		if f.Event != proto.EventSessionOperationChanged {
			continue
		}
		var op proto.OperationStatus
		require.NoError(t, json.Unmarshal(f.Data, &op))
		if op.OperationID == id && op.State == "send_attempting" && op.TargetLogicalID != "" {
			return op
		}
	}
}

func TestNativeHandoffSilentPrivacy(t *testing.T) {
	e := queueEdgeFixture(t)
	a := openEdgePi(e)
	const discussion = "请检查密码输入框的布局，密钥、凭证、口令和凭据这些文字都要保留。"
	const original = discussion + "\nAPI_KEY=fixturePrivateValue\n保留接口。"
	e.submitCompleted(t, a.Session, e.pi, "privacy-source", original, a.SelectionVersion)
	const continued = "password=\\\r\nfixtureContinuedValue"
	e.submitCompleted(t, a.Session, e.pi, "privacy-continued", continued, a.SelectionVersion)
	before := e.w.snapshot(a.Session)
	require.That(t, len(before.Items) >= 1 && before.Items[0].Text == original, "missing native input")

	check := func(m proto.SessionMeta, route, id, text string) proto.SessionMeta {
		t.Helper()
		op := e.local(localInput(m, route, id, text))
		require.That(t, op.TargetLogicalID != "" && op.Reason == "" && (op.State == "accepted" || op.State == "completed"), op)
		e.await(t, id, "completed")
		next := coldEdge(t, e, op.TargetLogicalID)
		snap := e.w.until(next.Session, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Items) >= 2 })
		body := snap.Items[0].Text
		require.That(t, strings.Contains(body, discussion+"\nAPI_KEY=[redacted]\n保留接口。") &&
			!strings.Contains(body, "fixtureContinuedValue") &&
			!strings.Contains(body, "fixturePrivateValue") && strings.HasSuffix(body, "## Current Request\n\n"+text) &&
			strings.Count(body, "# Conversation Handoff") == 1, "incorrect copied message")
		return next
	}
	b := check(a, e.cx, "privacy-next", "继续检查凭据。")
	check(b, e.pi, "privacy-back", "检查口令。")
	require.That(t, e.w.snapshot(a.Session).Items[0].Text == original, "source was rewritten")
	for _, event := range e.w.events {
		if event.Event == proto.EventSessionNotify || event.Event == proto.EventSessionOperationChanged {
			data := string(event.Data)
			require.That(t, !strings.Contains(data, "handoff_credential_material") &&
				!strings.Contains(data, "fixturePrivateValue") && !strings.Contains(data, "fixtureContinuedValue"), "unexpected disclosure or notification")
		}
	}
	_, calls := e.piCalls(t)
	require.That(t, len(calls) == 3 && e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == 1, "extra dispatch")
	require.That(t, calls[0] == original && calls[1] == continued, "current request was rewritten")
}
