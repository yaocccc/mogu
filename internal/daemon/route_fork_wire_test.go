//go:build linux

package daemon_test

import (
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func codexForkSource(t *testing.T, e edgeFixture) (proto.Snapshot, proto.SessionForkParams) {
	t.Helper()
	o := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{Cwd: e.root, RouteID: e.cx, CreationID: "source"})
	m := e.w.snapshot(o.Session.Session).Meta
	for _, text := range []string{"first", "second"} {
		e.submit(m.Session, e.cx, text, text, m.SelectionVersion, "accepted")
		e.await(t, text, "completed")
	}
	s := e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && len(s.Items) == 4 && s.Items[3].MessageIndex == 4
	})
	require.That(t, s.Meta.Phase == proto.PhaseLive && s.Items[0].Role == "user" && s.Items[0].Text == "first" && s.Items[2].Text == "second", s)
	return s, proto.SessionForkParams{Session: m.Session, Entry: s.Items[0].ID, AllowLogical: true}
}

// Check the backend's independent journal, including the native turn boundary.
func checkCodexForkCalls(t *testing.T, e edgeFixture, source string, wantTurns, wantForks int) {
	t.Helper()
	var first string
	var turns, forks, creates int
	for _, r := range edgeRows(t, filepath.Join(e.cxHome, "fixture-counts.jsonl")) {
		switch r["action"] {
		case "create":
			creates++
		case "turn/start":
			require.That(t, r["thread"] == source, r)
			if turns == 0 {
				first, _ = r["turn"].(string)
			}
			turns++
		case "thread/fork":
			require.That(t, r["thread"] == source && first != "" && r["turn"] == first, r)
			forks++
		case "thread/resume":
			t.Fatal("fork resumed a writer", r)
		}
	}
	require.That(t, turns == wantTurns && forks == wantForks && creates == 1, "unexpected native turns/forks/creates:", turns, forks, creates)
}

func TestCodexForkLive(t *testing.T) {
	e := queueEdgeFixture(t)
	before, p := codexForkSource(t, e)
	m := before.Meta
	observer := recoveryPeer(t, e.fixture)
	observer.events = nil
	f := callResult[proto.SessionForked](e.w, proto.MethodSessionFork, p)
	require.That(t, f.LogicalID != "" && f.LogicalID != m.LogicalID && f.ParentLogicalID == m.LogicalID, f)
	require.That(t, f.NativeID != "" && f.NativeID != m.NativeID && f.Turn == 1 && f.Cwd == e.root && f.File == "" && f.ParentFile == "", f)

	// Another client sees the child without requesting a discovery refresh.
	for !hasEvent(observer.events, proto.EventSessionsChanged) {
		observer.read()
	}
	list := callResult[proto.SessionsListResult](observer, proto.MethodSessionsList, proto.SessionsListParams{Cwd: e.root})
	require.That(t, len(list.Sessions) == 2 && slices.ContainsFunc(list.Sessions, func(r proto.SessionSummary) bool {
		return r.LogicalID == m.LogicalID && r.NativeID == m.NativeID && r.ParentLogicalID == ""
	}) && slices.ContainsFunc(list.Sessions, func(r proto.SessionSummary) bool {
		return r.LogicalID == f.LogicalID && r.NativeID == f.NativeID && r.ParentLogicalID == m.LogicalID && r.Source == "cx" && r.Session == ""
	}), list.Sessions)
	o := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: f.LogicalID})
	child := e.w.snapshot(o.Session.Session)
	c := child.Meta
	require.That(t, c.Phase == proto.PhaseCold && c.Session != m.Session && c.LogicalID == f.LogicalID && c.ParentLogicalID == m.LogicalID && c.NativeID == f.NativeID, c)
	require.That(t, len(child.Items) == 2 && child.Items[0].Role == "user" && child.Items[0].Text == "first" && child.Items[1].Role == "assistant" && child.Items[1].Text == "fixture answer", child.Items)

	// Still writing to the same live source, not a resumed or switched thread.
	after := e.w.snapshot(m.Session)
	require.That(t, after.Meta.Phase == proto.PhaseLive && after.Meta.NativeID == m.NativeID && after.Meta.BindingEpoch == m.BindingEpoch && after.Meta.SelectedRoute == m.SelectedRoute, after.Meta)
	require.That(t, reflect.DeepEqual(before.Items, after.Items), "fork changed source history", after.Items)
	e.submit(m.Session, e.cx, "third", "third", m.SelectionVersion, "accepted")
	e.await(t, "third", "completed")
	s := e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy && len(s.Items) == 6 })
	require.That(t, s.Items[4].Text == "third" && len(e.w.snapshot(c.Session).Items) == 2, s.Items)
	checkCodexForkCalls(t, e, m.NativeID, 3, 1)
}

func TestCodexForkCold(t *testing.T) {
	e := queueEdgeFixture(t)
	s, p := codexForkSource(t, e)
	e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: p.Session}, nil)
	require.That(t, e.w.snapshot(p.Session).Meta.Phase == proto.PhaseCold, "source not cold")

	// Neither capability negotiation alone nor the request flag alone suffices.
	e.w.forkFails(proto.CodeUnavailable, "unsupported_fork", p.Session, p.Entry)
	old := e.connect(t)
	old.fails(proto.CodeUnavailable, proto.MethodSessionFork, p)
	enableLogical(old)
	old.snapshot(p.Session)
	old.fails(proto.CodeUnavailable, proto.MethodSessionFork, p)
	invalid := p
	invalid.Entry = s.Items[1].ID
	err := e.w.wait(e.w.send(proto.MethodSessionFork, invalid), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == proto.ForkNoTurn, err)
	release := daemon.HoldWriterCleanup(t, e.s, "cx")
	e.w.fails(proto.CodeUnavailable, proto.MethodSessionFork, p)
	release()
	require.That(t, e.cxCount(t, "thread/fork") == 0, "blocked request reached native fork")

	f := callResult[proto.SessionForked](e.w, proto.MethodSessionFork, p)
	c := coldEdge(t, e, f.LogicalID)
	require.That(t, c.ParentLogicalID == s.Meta.LogicalID && c.Phase == proto.PhaseCold && len(e.w.snapshot(c.Session).Items) == 2, c)
	after := e.w.snapshot(p.Session)
	require.That(t, after.Meta.Phase == proto.PhaseCold && reflect.DeepEqual(after.Items, s.Items), after)
	checkCodexForkCalls(t, e, s.Meta.NativeID, 2, 1)
}

func TestCodexForkNoReplay(t *testing.T) {
	e := queueEdgeFixture(t)
	s, p := codexForkSource(t, e)
	for i, tc := range []struct{ mode, reason string }{
		{"rejectFork", "unsupported_fork"},
		{"ignoreForkCutoff", "delivery_unknown"},
		{"lostForkAck", "delivery_unknown"},
	} {
		writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]bool{tc.mode: true})
		err := e.w.wait(e.w.send(proto.MethodSessionFork, p), nil)
		require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == tc.reason, tc.mode, err)
		require.That(t, e.cxCount(t, "thread/fork") == i+1, tc.mode, "native fork skipped or retried")
	}
	require.That(t, reflect.DeepEqual(e.w.snapshot(p.Session).Items, s.Items), "fork failure changed source")
	checkCodexForkCalls(t, e, s.Meta.NativeID, 2, 3)
}

// A negotiated Pi alias can fork completed turns without the legacy Pi
// certificate. Old peers stay fenced out of the logical session.
func TestRoutedPiFork(t *testing.T) {
	e := queueEdgeFixture(t)
	o := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{Cwd: e.root, RouteID: e.pi, CreationID: "source"})
	h := o.Session.Session
	v := e.w.snapshot(h).Meta.SelectionVersion
	e.submit(h, e.pi, "first", "first question", v, "accepted")
	e.await(t, "first", "completed")
	first := usersUntil(e.w, h, 1, func(s proto.Snapshot) bool { return !s.Meta.Busy && len(s.Items) >= 2 })[0]
	before := len(e.w.snapshot(h).Items)
	got := e.w.forked(h, first)
	require.That(t, got.File != "" && got.LogicalID == "" && got.Turn == 1, got)
	e.connect(t).forkFails(proto.CodeUnavailable, "logical_session_required", h, first)
	require.That(t, len(e.w.snapshot(h).Items) == before && starts(t, e.root) == 1, "fork touched the source Pi")

	e.submit(h, e.pi, "held", "/fixture-hold", v, "accepted")
	users := usersUntil(e.w, h, 2, func(s proto.Snapshot) bool { return s.Meta.Busy })
	got = e.w.forked(h, users[0])
	require.That(t, got.File != "" && got.Turn == 1, got)
	e.w.forkFails(proto.CodeUnavailable, proto.ForkBusyTurn, h, users[1])
}

// Changing the tab's route without sending it does not hide fork.
func TestRoutedPiForkAfterUnsentPick(t *testing.T) {
	e := queueEdgeFixture(t)
	o := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{Cwd: e.root, RouteID: e.pi, CreationID: "source"})
	h := o.Session.Session
	v := e.w.snapshot(h).Meta.SelectionVersion
	e.submit(h, e.pi, "first", "first question", v, "accepted")
	e.await(t, "first", "completed")
	first := usersUntil(e.w, h, 1, func(s proto.Snapshot) bool { return !s.Meta.Busy && len(s.Items) >= 2 })[0]
	e.pick(h, e.cx, v)
	got := e.w.forked(h, first)
	require.That(t, got.File != "" && got.Turn == 1, got)
}
