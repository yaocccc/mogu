//go:build linux

package daemon_test

import (
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// The initial delivery check can run before session.new records success.
// Neither the first subscription nor a settled cache should report that
// transient block, even when no prompt is submitted.
func TestCreatedSessionRefreshesDeliveryWire(t *testing.T) {
	for _, name := range []string{"pi", "codex"} {
		t.Run(name, func(t *testing.T) {
			// Unlike fake_rpc.py's demo history, this Pi has no conversation:
			// its native identity won't be published until the first turn.
			e := queueEdgeFixture(t)
			route := e.pi
			if name == "codex" {
				route = e.cx
			}
			o := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{
				Cwd: e.root, RouteID: route, CreationID: "fresh-" + name,
			})
			h := o.Session.Session
			require.That(t, e.w.snapshot(h).Meta.SwitchState != "blocked", "stale pending-create evidence")
			e.w.call(proto.MethodSessionModels, proto.SessionRef{Session: h}, nil)
			waitFor(t, 3*time.Second, "fresh delivery check", func() bool {
				ready, reads := daemon.PresentationBurst(e.s, h)
				require.That(t, reads == 0, "extra delivery checks on publish", reads)
				return ready
			})
			m := e.w.snapshot(h).Meta
			require.That(t, m.SwitchState != "blocked" && slices.Contains(m.Intents, "next"), m.SwitchState, m.Intents)
		})
	}
}

func TestPiDraftObserverWire(t *testing.T) {
	t.Run("first", func(t *testing.T) { checkDraftObserver(t, queueEdgeFixture(t)) })
	t.Run("secondary", func(t *testing.T) { checkDraftObserver(t, piScenarioDaemon(t, "NewSend", 1).edgeFixture) })
}

func checkDraftObserver(t *testing.T, e edgeFixture) {
	t.Helper()
	a, b := e.w, recoveryPeer(t, e.fixture)
	v := proto.SessionNewParams{Cwd: e.root, RouteID: e.pi, CreationID: "shared-draft"}
	owner := callResult[proto.SessionOpened](a, proto.MethodSessionNew, v).Session
	h := owner.Session
	for _, w := range []*wire{a, b} {
		checkLive := func(l proto.SessionsLive) {
			t.Helper()
			require.That(t, len(l.Sessions) == 1 && l.Sessions[0].Session == h && l.Sessions[0].ReadOnly == (w == b) &&
				l.Sessions[0].Source == "" && !l.Sessions[0].NativeDelete, "draft live visibility", l.Sessions)
		}
		checkLive(callResult[proto.SessionsLive](w, proto.MethodSessionsLive, nil))
		events := decodedWireEvents[proto.SessionsLive](t, w.events, proto.EventSessionsLive)
		require.That(t, len(events) > 0, "missing draft in live pushes")
		for _, l := range events {
			checkLive(l)
		}
	}
	replay := callResult[proto.SessionOpened](b, proto.MethodSessionNew, v).Session
	require.That(t, !owner.ReadOnly && replay.Session == h && replay.ReadOnly && replay.LogicalID == owner.LogicalID &&
		owner.Source == "" && owner.Availability == "" && !owner.NativeDelete && !replay.NativeDelete, owner, replay)
	require.That(t, callResult[proto.OperationStatus](a, proto.MethodOperationsGet, proto.OperationRef{OperationID: v.CreationID}).State == "creating")

	a.call(proto.MethodSessionModels, proto.SessionRef{Session: h}, nil)
	waitFor(t, 3*time.Second, "draft delivery check", func() bool {
		ready, _ := daemon.PresentationBurst(e.s, h)
		return ready
	})
	version := a.snapshot(h).Meta.SelectionVersion
	patches := func(frames []proto.Frame) []proto.SessionMeta {
		t.Helper()
		var metas []proto.SessionMeta
		for _, patch := range decodedWireEvents[proto.Patch](t, frames, proto.EventSessionPatch) {
			if patch.Session == h && patch.Meta != nil {
				metas = append(metas, *patch.Meta)
			}
		}
		require.That(t, len(metas) > 0, "missing meta patch")
		return metas
	}
	check := func(m proto.SessionMeta, observer bool) {
		t.Helper()
		require.That(t, m.ReadOnly == observer && m.SwitchState != "blocked", m)
		if observer {
			require.That(t, len(m.Intents) == 0 && m.Actions == (proto.SessionActions{}), m.Intents, m.Actions)
		} else {
			require.That(t, slices.Contains(m.Intents, "next"), m.Intents)
		}
	}
	// Changing the selection version forces a meta patch even when the
	// selected route stays the same. Check both recipients of that revision.
	for _, budget := range []int{0, 64 << 10} {
		ref := proto.SessionRef{Session: h, MaxBytes: budget}
		check(callResult[proto.Snapshot](b, proto.MethodSessionSubscribe, ref).Meta, true)
		startA, startB := len(a.events), len(b.events)
		version = e.pick(h, e.pi, version)
		check(a.snapshot(h).Meta, false)
		check(callResult[proto.Snapshot](b, proto.MethodSessionSubscribe, ref).Meta, true)
		for w, start := range map[*wire]int{a: startA, b: startB} {
			metas := patches(w.events[start:])
			for _, m := range metas {
				check(m, w == b)
			}
			require.That(t, metas[len(metas)-1].SelectionVersion == version, "missing selection patch", version, budget)
		}
	}
	m := b.snapshot(h).Meta
	err := b.wait(b.send(proto.MethodSessionSubmit, localInput(m, e.pi, "observer-input", "from B")), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "identity_pending", err)
	start := len(b.events)
	e.submit(h, e.pi, "owner-input", "from A", version, "accepted")
	e.await(t, "owner-input", "completed")
	e.await(t, v.CreationID, "bound")
	b.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.ReadOnly && slices.Contains(s.Meta.Intents, "next")
	})
	bound := patches(b.events[start:])
	check(bound[len(bound)-1], false)
	confirmed := bound[len(bound)-1]
	require.That(t, confirmed.Source != "" && confirmed.Availability == "available" && confirmed.LogicalID == owner.LogicalID &&
		confirmed.NativeID == owner.NativeID && !confirmed.ReadOnly, confirmed)
	_, prompts := e.piCalls(t)
	require.That(t, slices.Equal(prompts, []string{"from A"}), prompts)
}
