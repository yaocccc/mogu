//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestCodexCompactColdRejectedAndLiveSucceeds(t *testing.T) {
	e := queueEdgeFixture(t)
	blockOldSessionLocks(t, filepath.Join(e.root, "home"))
	m := discoveredCodex(t, e)
	require.That(t, !m.ReadOnly && m.Phase == proto.PhaseCold && !m.Actions.Compact, m)
	p := proto.CompactParams{Session: m.Session, Instructions: "keep details"}
	err := e.w.wait(e.w.send(proto.MethodSessionCompact, p), nil)
	require.That(t, err != nil && err.Code == proto.CodeBadRequest && strings.Contains(err.Message, "instructions"), err)
	p.Instructions = ""
	err = e.w.wait(e.w.send(proto.MethodSessionCompact, p), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "writer_inactive", err)
	require.That(t, e.cxCount(t, "thread/resume") == 0 && e.cxCount(t, "thread/compact/start") == 0, "cold compact started a writer")

	// Resume normal execution first so compaction runs against an active live writer.
	e.submitCompleted(t, m.Session, e.cx, "resume", "resume live", m.SelectionVersion)
	live := e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Phase == proto.PhaseLive && !s.Meta.Busy && s.Meta.Actions.Compact
	})
	baseItems := len(live.Items)

	release := daemon.HoldWriterCleanup(t, e.s, "cx")
	err = e.w.wait(e.w.send(proto.MethodSessionCompact, p), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "cleanup_pending", err)
	release()
	require.That(t, e.cxCount(t, "thread/compact/start") == 0, "compacted a blocked writer")

	for n := 1; n <= 2; n++ {
		e.w.call(proto.MethodSessionCompact, p, nil)
		s := e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
			return !s.Meta.Compacting && !s.Meta.Busy && len(s.Items) == baseItems+n
		})
		require.That(t, s.Meta.Phase == proto.PhaseLive && s.Meta.NativeID == m.NativeID && s.Items[0].Text == "CLI input" && s.Items[baseItems+n-1].Role == "compaction", s)
	}
	require.That(t, e.cxCount(t, "thread/resume") == 1 && e.cxCount(t, "thread/compact/start") == 2 && e.cxCount(t, "turn/start") == 1 && e.cxCount(t, "create") == 0, "wrong native calls")
	e.submitCompleted(t, m.Session, e.cx, "after", "after compact", m.SelectionVersion)
}

func TestCodexCompactBusyAndAbort(t *testing.T) {
	e := queueEdgeFixture(t)
	m := discoveredCodex(t, e)
	e.submitCompleted(t, m.Session, e.cx, "resume", "resume live", m.SelectionVersion)
	e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Phase == proto.PhaseLive && !s.Meta.Busy && s.Meta.Actions.Compact
	})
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
		e.w.fails(proto.CodeBusy, method, params)
	}
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: m.Session, BindingEpoch: &meta.BindingEpoch}, nil)
	require.That(t, e.w.wait(id, nil) != nil, "interruption reported success")
	require.That(t, !e.w.snapshot(m.Session).Meta.Compacting && e.cxCount(t, "turn/start") == 1 && e.cxCount(t, "thread/compact/start") == 1, "overlap or stale status")

	e.submit(m.Session, e.cx, "active", "active", m.SelectionVersion, "accepted")
	e.submit(m.Session, e.cx, "queued", "queued", m.SelectionVersion, "queued")
	err := e.w.wait(e.w.send(proto.MethodSessionCompact, p), nil)
	require.That(t, err != nil && err.Code == proto.CodeBusy && e.cxCount(t, "thread/compact/start") == 1, err)
}

func TestCodexCompactSurvivesDisconnect(t *testing.T) {
	e := queueEdgeFixture(t)
	m := discoveredCodex(t, e)
	e.submitCompleted(t, m.Session, e.cx, "resume", "resume live", m.SelectionVersion)
	e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Phase == proto.PhaseLive && !s.Meta.Busy && s.Meta.Actions.Compact
	})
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

func TestCodexCompactHandoffTarget(t *testing.T) {
	e := queueEdgeFixture(t)
	m, v := reviewHandoff(t, e)
	e.w.call(proto.MethodSessionCompact, proto.CompactParams{Session: m.Session}, nil)
	// The native result can precede its projection. Activity arriving during
	// the close probe invalidates it, even when the writer is already idle.
	e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Compacting && !s.Meta.Busy && len(s.Items) > 0 && s.Items[len(s.Items)-1].Role == "compaction"
	})
	e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: m.Session}, nil)
	e.submitCompleted(t, m.Session, e.cx, "resume", "after compact", v)
	require.That(t, e.cxCount(t, "thread/compact/start") == 1, "unexpected compact count")
}

func TestPiCompactInstructions(t *testing.T) {
	f := setup(t, 0)
	w := f.connect(t)
	i := appliedPiSession(t, w)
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
			e.submitCompleted(t, m.Session, e.cx, "resume", "resume live", m.SelectionVersion)
			e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
				return s.Meta.Phase == proto.PhaseLive && !s.Meta.Busy && s.Meta.Actions.Compact
			})
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{mode: true})
			err := e.w.wait(e.w.send(proto.MethodSessionCompact, proto.CompactParams{Session: m.Session}), nil)
			require.That(t, err != nil && (mode != "lostTurnAck" || err.Reason == "delivery_unknown"), err)
			require.That(t, !e.w.snapshot(m.Session).Meta.Compacting && e.cxCount(t, "thread/compact/start") == 1, "stale status or retry")
		})
	}
}

func heldPiCompactScript(t *testing.T, base string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "held-compact-pi.py")
	script := `#!/usr/bin/env python3
import json, os, pathlib, subprocess, sys, time
root = pathlib.Path(os.environ['MOGU_TEST_DIR'])
gate = root / 'hold-compact'
entered = root / 'compact-entered'
proc = subprocess.Popen([sys.executable, ` + `r"` + base + `"` + `] + sys.argv[1:], stdin=subprocess.PIPE)
try:
    for line in sys.stdin:
        q = json.loads(line)
        if q.get('type') == 'compact' and gate.exists():
            entered.write_text(q.get('customInstructions', ''))
            deadline = time.monotonic() + 10
            while gate.exists() and proc.poll() is None and time.monotonic() < deadline:
                time.sleep(0.01)
        if proc.poll() is not None:
            break
        proc.stdin.write(line.encode('utf-8'))
        proc.stdin.flush()
finally:
    if proc.stdin:
        proc.stdin.close()
    sys.exit(proc.wait())
`
	require.NoError(t, os.WriteFile(bin, []byte(script), 0700))
	return bin
}

func TestPiCompactRejectsConcurrentRequestsAndNoPipeline(t *testing.T) {
	e := edgeBackendFixture(t, func(c *daemon.Config) {
		c.BackendConfigs[0].Bin = heldPiCompactScript(t, c.BackendConfigs[0].Bin)
	})
	p := piScenarioRun{t: t, edgeFixture: e}
	m := e.newEdgeSession(e.pi, "pi-compact")
	e.submitCompleted(t, m.Session, e.pi, "seed", "seed prompt", m.SelectionVersion)
	e.submitCompleted(t, m.Session, e.pi, "certify", "certify selection", m.SelectionVersion)
	ready := e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && s.Meta.Actions.Compact && s.Meta.Actions.CompactInstructions
	}).Meta
	observer := e.connect(t)
	obsReady := observer.snapshot(m.Session).Meta
	require.That(t, !obsReady.Busy && obsReady.Actions.Compact && obsReady.Actions.CompactInstructions, obsReady)

	gate := filepath.Join(e.root, "hold-compact")
	entered := filepath.Join(e.root, "compact-entered")
	require.NoError(t, os.WriteFile(gate, []byte("1"), 0600))
	t.Cleanup(func() { _ = os.Remove(gate) })

	firstID := e.w.send(proto.MethodSessionCompact, proto.CompactParams{
		Session: m.Session, Instructions: "first",
	})
	waitFor(t, 5*time.Second, "Pi received first compact", func() bool {
		_, err := os.Stat(entered)
		return err == nil
	})
	during := e.w.snapshot(m.Session).Meta
	require.That(t, during.Compacting && during.Busy && !during.Actions.Compact && !during.Actions.CompactInstructions &&
		!during.Actions.Commands && !during.Actions.Fork, during)
	_, replied := e.w.replies[firstID]
	require.That(t, !replied, "first compact finished before gate released")

	// Repeated compactions and incompatible controls must fail busy immediately, never pipeline.
	for method, params := range map[string]any{
		proto.MethodSessionCompact:  proto.CompactParams{Session: m.Session, Instructions: "second"},
		proto.MethodSessionCommands: proto.SessionRef{Session: m.Session},
		proto.MethodSessionDequeue:  proto.SessionRef{Session: m.Session},
		proto.MethodSessionClose:    proto.SessionCloseParams{Session: m.Session},
		proto.MethodSessionSubmit: proto.SubmitParams{
			Session: m.Session, OperationID: "overlap", Intent: "next",
			RouteID: e.pi, Text: "overlap", ExpectedSelectionVersion: &ready.SelectionVersion,
		},
	} {
		e.w.fails(proto.CodeBusy, method, params)
	}
	// A second subscribed client observes the compacting patch and receives
	// busy immediately on a racing compact against the original owner target.
	obsDuring := observer.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Compacting && !s.Meta.Actions.Compact && !s.Meta.Actions.Fork
	}).Meta
	require.That(t, obsDuring.Compacting && obsDuring.Busy && !obsDuring.Actions.Compact, obsDuring)
	observer.fails(proto.CodeBusy, proto.MethodSessionCompact, proto.CompactParams{
		Session: m.Session, Target: observedOwner(obsReady), Instructions: "client-b",
	})
	// session.fork during active compaction explicitly rejects immediately with
	// unavailable / fork_changed (without queuing) rather than busy.
	forkErr := e.w.wait(e.w.send(proto.MethodSessionFork, proto.SessionForkParams{
		Session: m.Session, Entry: "u1",
	}), nil)
	require.That(t, forkErr != nil && forkErr.Code == proto.CodeUnavailable && forkErr.Reason == proto.ForkChanged, forkErr)
	// A third plain compact also returns busy immediately.
	e.w.fails(proto.CodeBusy, proto.MethodSessionCompact, proto.CompactParams{Session: m.Session})

	require.NoError(t, os.Remove(gate))
	e.w.mustWait(firstID, nil)
	after := e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Compacting && !s.Meta.Busy && s.Meta.Actions.Compact
	}).Meta
	require.That(t, after.Actions.Compact && after.Actions.CompactInstructions, after)

	// Only the single accepted compaction reached Pi; no delayed second compact ran.
	calls := p.journal("compact")
	require.That(t, len(calls) == 1 && calls[0]["customInstructions"] == "first", calls)

	// A subsequent sequential compact succeeds, and ordinary message queueing stays intact.
	e.w.call(proto.MethodSessionCompact, proto.CompactParams{Session: m.Session, Instructions: "after"}, nil)
	calls = p.journal("compact")
	require.That(t, len(calls) == 2 && calls[1]["customInstructions"] == "after", calls)
	e.submitCompleted(t, m.Session, e.pi, "post", "after compact", ready.SelectionVersion)
	_, prompts := e.piCalls(t)
	require.That(t, slices.Equal(prompts, []string{"seed prompt", "certify selection", "after compact"}), prompts)
}

func TestPiCompactColdRejectedAndUnrelatedSessionIsolation(t *testing.T) {
	e := edgeBackendFixture(t, func(c *daemon.Config) {
		c.BackendConfigs[0].Bin = heldPiCompactScript(t, c.BackendConfigs[0].Bin)
	})
	p := piScenarioRun{t: t, edgeFixture: e}

	// Session A: cold Pi session with applied selection must not advertise or start compact.
	a := e.newEdgeSession(e.pi, "sess-a")
	e.submitCompleted(t, a.Session, e.pi, "a-seed", "a seed", a.SelectionVersion)
	e.submitCompleted(t, a.Session, e.pi, "a-certify", "a certify", a.SelectionVersion)
	e.w.until(a.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && s.Meta.Actions.Compact
	})
	e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: a.Session}, nil)
	coldA := e.w.until(a.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Phase == proto.PhaseCold && s.Meta.Actions.Commands
	}).Meta
	require.That(t, !coldA.Actions.Compact && !coldA.Actions.CompactInstructions, coldA.Actions)
	startsBefore := len(p.journal("start"))
	coldErr := e.w.wait(e.w.send(proto.MethodSessionCompact, proto.CompactParams{
		Session: a.Session, Instructions: "cold-a",
	}), nil)
	require.That(t, coldErr != nil && coldErr.Code == proto.CodeUnavailable && coldErr.Reason == "writer_inactive", coldErr)
	require.That(t, len(p.journal("start")) == startsBefore && len(p.journal("compact")) == 0,
		"cold compact started a writer or ran compact")

	// Session B: unrelated session that must stay usable while A is compacting.
	b := e.newEdgeSession(e.pi, "sess-b")
	e.submitCompleted(t, b.Session, e.pi, "b-seed", "b seed", b.SelectionVersion)
	e.submitCompleted(t, b.Session, e.pi, "b-certify", "b certify", b.SelectionVersion)
	e.w.until(b.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && s.Meta.Actions.Compact
	})

	// Resume session A via a normal turn, then run live compaction while B remains unaffected.
	e.submitCompleted(t, a.Session, e.pi, "a-resume", "a resume", a.SelectionVersion)
	e.w.until(a.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Phase == proto.PhaseLive && !s.Meta.Busy && s.Meta.Actions.Compact
	})

	gate := filepath.Join(e.root, "hold-compact")
	entered := filepath.Join(e.root, "compact-entered")
	require.NoError(t, os.WriteFile(gate, []byte("1"), 0600))
	t.Cleanup(func() { _ = os.Remove(gate) })

	compactA := e.w.send(proto.MethodSessionCompact, proto.CompactParams{
		Session: a.Session, Instructions: "live-a",
	})
	waitFor(t, 5*time.Second, "live Pi compact entered", func() bool {
		_, err := os.Stat(entered)
		return err == nil
	})
	e.w.fails(proto.CodeBusy, proto.MethodSessionCompact, proto.CompactParams{Session: a.Session, Instructions: "dup-a"})

	// While A is compacting, unrelated session B delivers ordinary messages without delay.
	e.submitCompleted(t, b.Session, e.pi, "b-during", "b during a compact", b.SelectionVersion)

	require.NoError(t, os.Remove(gate))
	e.w.mustWait(compactA, nil)
	liveA := e.w.until(a.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Phase == proto.PhaseLive && !s.Meta.Compacting && !s.Meta.Busy && s.Meta.Actions.Compact
	}).Meta
	require.That(t, liveA.BindingEpoch > coldA.BindingEpoch, liveA, coldA)
	require.That(t, len(p.journal("compact")) == 1, p.journal("compact"))
	e.submitCompleted(t, a.Session, e.pi, "a-after", "a after compact", a.SelectionVersion)
}
