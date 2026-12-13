//go:build linux

package daemon_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestCodexCompactColdAndLive(t *testing.T) {
	e := queueEdgeFixture(t)
	blockOldSessionLocks(t, filepath.Join(e.root, "home"))
	m := discoveredCodex(t, e)
	require.That(t, !m.ReadOnly && m.Owner == "" && m.Phase == proto.PhaseCold, m)
	p := proto.CompactParams{Session: m.Session, Instructions: "keep details"}
	err := e.w.wait(e.w.send(proto.MethodSessionCompact, p), nil)
	require.That(t, err != nil && err.Code == proto.CodeBadRequest && strings.Contains(err.Message, "instructions"), err)
	p.Instructions = ""
	release := daemon.HoldWriterCleanup(t, e.s, "cx")
	err = e.w.wait(e.w.send(proto.MethodSessionCompact, p), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "cleanup_pending", err)
	release()
	require.That(t, e.cxCount(t, "thread/resume") == 0 && e.cxCount(t, "thread/compact/start") == 0, "opened a blocked writer")

	for n := 1; n <= 2; n++ {
		e.w.call(proto.MethodSessionCompact, p, nil)
		s := e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
			return !s.Meta.Compacting && !s.Meta.Busy && len(s.Items) == n+1
		})
		require.That(t, s.Meta.Phase == proto.PhaseLive && s.Meta.NativeID == m.NativeID && s.Items[0].Text == "CLI input" && s.Items[n].Role == "compaction", s)
	}
	require.That(t, e.cxCount(t, "thread/resume") == 1 && e.cxCount(t, "thread/compact/start") == 2 && e.cxCount(t, "turn/start") == 0 && e.cxCount(t, "create") == 0, "wrong native calls")
	e.submit(m.Session, e.cx, "after", "after compact", m.SelectionVersion, "accepted")
	e.await(t, "after", "completed")
}

func TestCodexCompactBusyAndAbort(t *testing.T) {
	e := queueEdgeFixture(t)
	m := discoveredCodex(t, e)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"holdTurn": true})
	p := proto.CompactParams{Session: m.Session}
	id := e.w.send(proto.MethodSessionCompact, p)
	waitFor(t, 5*time.Second, "native compact start", func() bool { return e.cxCount(t, "thread/compact/start") == 1 })
	meta := e.w.snapshot(m.Session).Meta
	require.That(t, meta.Compacting && meta.Busy, meta)
	_, replied := e.w.replies[id]
	require.That(t, !replied, "start ACK reported as completion")
	for method, params := range map[string]any{
		proto.MethodSessionCompact: p,
		proto.MethodSessionClose:   proto.SessionCloseParams{Session: m.Session},
		proto.MethodSessionSubmit:  proto.SubmitParams{Session: m.Session, OperationID: "overlap", Intent: "next", RouteID: e.cx, Text: "overlap", ExpectedSelectionVersion: &m.SelectionVersion},
	} {
		err := e.w.wait(e.w.send(method, params), nil)
		require.That(t, err != nil && err.Code == proto.CodeBusy, method, err)
	}
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: m.Session, BindingEpoch: &meta.BindingEpoch}, nil)
	require.That(t, e.w.wait(id, nil) != nil, "interruption reported success")
	require.That(t, !e.w.snapshot(m.Session).Meta.Compacting && e.cxCount(t, "turn/start") == 0 && e.cxCount(t, "thread/compact/start") == 1, "overlap or stale status")

	e.submit(m.Session, e.cx, "active", "active", m.SelectionVersion, "accepted")
	e.submit(m.Session, e.cx, "queued", "queued", m.SelectionVersion, "queued")
	err := e.w.wait(e.w.send(proto.MethodSessionCompact, p), nil)
	require.That(t, err != nil && err.Code == proto.CodeBusy && e.cxCount(t, "thread/compact/start") == 1, err)
}

func TestCodexCompactSurvivesDisconnect(t *testing.T) {
	e := queueEdgeFixture(t)
	m := discoveredCodex(t, e)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"holdTurn": true})
	other := recoveryPeer(t, e.fixture)
	other.send(proto.MethodSessionCompact, proto.CompactParams{Session: m.Session})
	waitFor(t, 5*time.Second, "native compact start", func() bool { return e.cxCount(t, "thread/compact/start") == 1 })
	other.c.CloseNow()
	meta := e.w.snapshot(m.Session).Meta
	require.That(t, meta.Compacting, meta)
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: m.Session, BindingEpoch: &meta.BindingEpoch}, nil)
	e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Compacting })
	require.That(t, e.cxCount(t, "thread/compact/start") == 1 && e.cxCount(t, "turn/interrupt") == 1, "replayed or abandoned compact")
}

func TestCodexCompactLegacyTimeline(t *testing.T) {
	e := legacyQueueEdgeFixture(t)
	m, v := reviewHandoff(t, e)
	e.w.call(proto.MethodSessionCompact, proto.CompactParams{Session: m.Session}, nil)
	e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: m.Session}, nil)
	// The cold resume verifies the full current segment against its checkpoint.
	e.submit(m.Session, e.cx, "resume", "after compact", v, "accepted")
	e.await(t, "resume", "completed")
	require.That(t, e.cxCount(t, "thread/compact/start") == 1, "unexpected compact count")
}

func TestPiCompactInstructions(t *testing.T) {
	f := setup(t, 0)
	w := f.connect(t)
	i := w.create()
	w.call(proto.MethodClientEnableFeatures, proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions, proto.FeatureModelRoutes}}, nil)
	w.call(proto.MethodSessionCompact, proto.CompactParams{Session: i.Session, Instructions: "keep details"}, nil)
	for _, row := range edgeRows(t, filepath.Join(f.root, "wire.jsonl")) {
		if c, ok := row["command"].(map[string]any); ok && c["type"] == "compact" && c["customInstructions"] == "keep details" {
			return
		}
	}
	t.Fatal("missing custom instructions in Pi request")
}

func TestCodexCompactFailure(t *testing.T) {
	for _, mode := range []string{"failTurn", "lostTurnAck"} {
		t.Run(mode, func(t *testing.T) {
			e := queueEdgeFixture(t)
			m := discoveredCodex(t, e)
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{mode: true})
			err := e.w.wait(e.w.send(proto.MethodSessionCompact, proto.CompactParams{Session: m.Session}), nil)
			require.That(t, err != nil && (mode != "lostTurnAck" || err.Reason == "delivery_unknown"), err)
			require.That(t, !e.w.snapshot(m.Session).Meta.Compacting && e.cxCount(t, "thread/compact/start") == 1, "stale status or retry")
		})
	}
}
