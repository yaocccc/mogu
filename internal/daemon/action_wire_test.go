//go:build linux

package daemon_test

import (
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Keep the actual adapters, but remove optional declarations. Method
// availability or a familiar driver name is not authority to execute.
func limitedActions(t *testing.T) edgeFixture {
	t.Helper()
	return edgeBackendFixture(t, func(c *daemon.Config) {
		a, b := c.BackendConfigs[0], c.BackendConfigs[1]
		pd := newWirePi(t, a.Root, a.Bin)
		cd := newWireCodex(t, b.Root, b.Bin)
		var err error
		c.Backends, err = driver.NewRegistry(
			driver.Instance{ID: a.ID, Kind: a.Driver, Driver: pd, Health: driver.Ready, Capabilities: driver.Capabilities{Compact: true}},
			driver.Instance{ID: b.ID, Kind: b.Driver, Driver: cd, Health: driver.Ready},
		)
		require.NoError(t, err)
		c.BackendConfigs = nil
	})
}

func TestUndeclaredActions(t *testing.T) {
	t.Run("draft", func(t *testing.T) {
		e := limitedActions(t)
		h := e.newEdgeSession(e.pi, "limited").Session
		p := piScenarioRun{t: t, edgeFixture: e}
		for _, tc := range []struct {
			method, native, code string
		}{
			{proto.MethodSessionCommands, "get_commands", proto.CodeUnavailable},
			{proto.MethodSessionDequeue, "clear_queue", proto.CodeUnavailable},
			{proto.MethodSessionCompact, "compact", proto.CodeBadRequest},
		} {
			before := len(p.journal(tc.native))
			var args any = proto.SessionRef{Session: h}
			if tc.method == proto.MethodSessionCompact {
				args = proto.CompactParams{Session: h, Instructions: "must not be ignored"}
			}
			err := e.w.wait(e.w.send(tc.method, args), nil)
			if calls := len(p.journal(tc.native)) - before; err == nil || err.Code != tc.code || calls != 0 {
				t.Errorf("%s: error=%v, native requests=%d", tc.method, err, calls)
			}
		}
		before := len(p.journal("compact"))
		e.w.fails(proto.CodeUnavailable, proto.MethodSessionCompact, proto.CompactParams{Session: h})
		require.That(t, len(p.journal("compact")) == before, "unpublished draft allowed manual compaction")
	})
	t.Run("saved", func(t *testing.T) {
		e := limitedActions(t)
		m := e.newEdgeSession(e.pi, "limited")
		e.submitCompleted(t, m.Session, e.pi, "ask", "first", m.SelectionVersion)
		user := usersUntil(e.w, m.Session, 1, func(s proto.Snapshot) bool {
			return !s.Meta.Busy && len(s.Items) >= 2 && s.Meta.Availability == "available"
		})[0]
		p := piScenarioRun{t: t, edgeFixture: e}
		beforeCompact := len(p.journal("compact"))
		e.w.call(proto.MethodSessionCompact, proto.CompactParams{Session: m.Session}, nil)
		require.That(t, len(p.journal("compact")) == beforeCompact+1, "plain compact on published session was not preserved")
		before := len(p.journal("get_entries"))
		err := e.w.wait(e.w.send(proto.MethodSessionFork, proto.SessionForkParams{Session: m.Session, Entry: user}), nil)
		require.That(t, err != nil && err.Reason == "unsupported_fork" && len(p.journal("get_entries")) == before, err, before, len(p.journal("get_entries")))

		e.submit(m.Session, e.pi, "active", "/controller-hold", m.SelectionVersion, "accepted")
		in := proto.SubmitParams{Session: m.Session, RouteID: e.pi, ExpectedSelectionVersion: &m.SelectionVersion, OperationID: "later", Intent: "followUp", Text: "unavailable"}
		err = e.w.wait(e.w.send(proto.MethodSessionSubmit, in), nil)
		require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "unsupported_intent", err)
		e.submit(m.Session, e.pi, "later", "after", m.SelectionVersion, "queued")
		_, inputs := e.piCalls(t)
		require.That(t, slices.Equal(inputs, []string{"first", "/controller-hold"}), inputs)
	})
	t.Run("controller", func(t *testing.T) {
		e := limitedActions(t)
		s, fork := codexForkSource(t, e)
		err := e.w.wait(e.w.send(proto.MethodSessionFork, fork), nil)
		checkCodexForkCalls(t, e, s.Meta.NativeID, 2, 0)
		require.That(t, err != nil && err.Reason == "unsupported_fork", err)
		e.w.fails(proto.CodeUnavailable, proto.MethodSessionCompact, proto.CompactParams{Session: fork.Session})
		require.That(t, e.cxCount(t, "thread/compact/start") == 0, "undeclared compact reached owner")
	})
}

func TestActionCeilingIsNotABinding(t *testing.T) {
	fake := drivertest.New(drivertest.Config{Kind: "custom", Namespace: "one", Models: []driver.Model{{Provider: "p", ID: "m"}}})
	cfg := routeWireConfig(t, t.TempDir(), driver.Instance{
		ID: "other", Kind: "custom", Driver: fake, Health: driver.Ready,
		Capabilities: driver.Capabilities{Fork: true, Compact: true, CompactInstructions: true, Commands: true, Dequeue: true},
	})
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	r := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, nil).Routes[0]
	h := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{CreationID: "new", RouteID: r.RouteID}).Session.Session
	// Finish the asynchronous create check before fetching models. The
	// directory change itself must make the selected route's intents visible.
	waitFor(t, 3*time.Second, "delivery evidence", func() bool {
		ready, _ := daemon.PresentationBurst(f.s, h)
		return ready
	})
	before := w.snapshot(h)
	w.call(proto.MethodSessionModels, proto.SessionRef{Session: h}, nil)
	m := w.snapshot(h).Meta
	require.That(t, len(before.Meta.Intents) == 0 && len(m.Intents) == 1 && m.Intents[0] == "next",
		"stale session after directory fetch", before.Meta.Intents, m.Intents)
	updates := decodedWireEvents[proto.Patch](t, w.events, proto.EventSessionPatch)
	for _, p := range updates {
		if p.Session == h && p.Revision > before.Revision {
			require.NoError(t, before.Apply(p))
		}
	}
	require.That(t, len(before.Meta.Intents) == 1 && before.Meta.Intents[0] == "next" &&
		before.Meta.Actions == (proto.SessionActions{}), "missing or stale permission patch", before.Meta.Actions, before.Meta.Intents)
	require.That(t, m.Phase == proto.PhaseLive && !m.ReadOnly && m.Actions == (proto.SessionActions{}), m.Actions)
	for _, method := range []string{proto.MethodSessionCompact, proto.MethodSessionCommands, proto.MethodSessionDequeue} {
		w.fails(proto.CodeUnavailable, method, proto.SessionRef{Session: h})
	}
	c := fake.Counts()
	require.That(t, c.Opened == 1 && c.NativeSends == 0 && c.Stops == 0, c)
}

func TestAdvertisedOwnerActions(t *testing.T) {
	t.Run("private", func(t *testing.T) {
		p := piScenarioFixture(t, "NewSend", 0)
		m := p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool {
			return s.Meta.Actions.Commands
		}).Meta
		require.That(t, m.Source == "" && !m.ReadOnly && m.Actions == (proto.SessionActions{
			Commands: true,
		}), m.Actions)
		require.That(t, p.view.Meta.ReadOnly && p.view.Meta.Actions == (proto.SessionActions{}), p.view.Meta.Actions)
		// The observer's subscription stays in place throughout the owner change.
		start := p.view.Revision
		s := p.turn("first", "publish")
		require.That(t, p.view.Revision > start && p.view.Revision == s.Revision && p.view.Meta.Actions.Fork &&
			!p.view.Meta.ReadOnly && p.view.Meta.Source == p.owner.ID, p.view.Meta)
	})
	t.Run("selection", func(t *testing.T) {
		f := setup(t, 0)
		a, b, h, alternate := piRoutePair(t, f)
		pick := pickPiRoute(a, h, alternate.RouteID, "")
		requirePiFenced(b, h.Session)
		m := b.snapshot(h.Session).Meta
		require.That(t, m.SelectionVersion == pick.SelectionVersion && !m.Actions.Commands && !m.Actions.Compact, m.Actions)
		op := a.turn(pick, "confirm")
		a.waitCompleted(t, &op, op.OperationID, 5*time.Second, "confirmed choice")
		ready := b.until(h.Session, 3*time.Second, func(s proto.Snapshot) bool {
			return s.Meta.Actions.Commands && s.Meta.Actions.CompactInstructions
		}).Meta
		require.That(t, ready.Actions.Compact && ready.Actions.Fork && !ready.Actions.Dequeue, ready.Actions)
		b.call(proto.MethodSessionCommands, proto.SessionRef{Session: h.Session}, nil)
		// A staged change fences commands/compact, not a completed fork.
		b.events = nil
		next := pickPiRoute(a, pick, h.SelectedRoute, "")
		for {
			patch := readWireEvent[proto.Patch](b, proto.EventSessionPatch)
			if patch.Session == h.Session && patch.Meta != nil && patch.Meta.SelectionVersion == next.SelectionVersion {
				c := patch.Meta.Actions
				require.That(t, c.Fork && !c.Compact && !c.CompactInstructions && !c.Commands, c)
				break
			}
		}
		requirePiFenced(b, h.Session)
	})
	t.Run("cold", func(t *testing.T) {
		e := queueEdgeFixture(t)
		m := discoveredCodex(t, e)
		ready := e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool {
			return s.Meta.Actions.Fork
		}).Meta
		require.That(t, ready.Phase == proto.PhaseCold && ready.Actions == (proto.SessionActions{
			Fork: true, Handoff: true,
		}), ready)
		err := e.w.wait(e.w.send(proto.MethodSessionCompact, proto.CompactParams{Session: m.Session}), nil)
		require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "writer_inactive", err)
		require.That(t, e.cxCount(t, "thread/resume") == 0 && e.cxCount(t, "thread/compact/start") == 0, "cold compact or declaration started a writer")
	})
	t.Run("partial", func(t *testing.T) {
		e := limitedActions(t)
		m := e.newEdgeSession(e.pi, "partial")
		draft := e.w.snapshot(m.Session).Meta.Actions
		require.That(t, !draft.Compact && !draft.Handoff, draft)
		e.submitCompleted(t, m.Session, e.pi, "publish", "first", m.SelectionVersion)
		s := e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Actions.Compact })
		require.That(t, s.Meta.Actions == (proto.SessionActions{Compact: true, Handoff: true}), s.Meta.Actions)
	})
}

func TestStaleNativeActions(t *testing.T) {
	// The handle can survive writer replacement, a return to cold, or a
	// different selection. A click on the old view must NOT act on the new one.
	for _, tc := range []struct {
		method, native, stale, reason string
	}{
		{proto.MethodSessionCommands, "get_commands", "bindingEpoch", "stale_binding"},
		{proto.MethodSessionCompact, "compact", "selectionVersion", "selection_conflict"},
		{proto.MethodSessionDequeue, "clear_queue", "phase", "stale_binding"},
	} {
		t.Run(tc.method, func(t *testing.T) {
			p := piScenarioFixture(t, "Actions", 0)
			if tc.method == proto.MethodSessionCompact {
				p.turn("seed", "seed")
				p.turnAt("certify", "certify", 3)
				p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy && s.Meta.Actions.Compact })
			}
			m := p.w.snapshot(p.h).Meta
			require.That(t, m.Phase == proto.PhaseLive && !m.ReadOnly, m)
			before := len(p.journal(tc.native))
			target := map[string]any{"bindingEpoch": m.BindingEpoch, "phase": m.Phase, "selectionVersion": m.SelectionVersion}
			switch tc.stale {
			case "bindingEpoch":
				target[tc.stale] = m.BindingEpoch + 1
			case "selectionVersion":
				target[tc.stale] = m.SelectionVersion + 1
			case "phase":
				target[tc.stale] = proto.PhaseCold
			}
			args := map[string]any{"session": p.h, "target": target}
			err := p.w.wait(p.w.send(tc.method, args), nil)
			count := len(p.journal(tc.native)) - before
			require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == tc.reason && count == 0, err, "native requests:", count)
			args["target"] = map[string]any{"bindingEpoch": m.BindingEpoch, "phase": m.Phase, "selectionVersion": m.SelectionVersion}
			p.w.call(tc.method, args, nil)
			require.That(t, len(p.journal(tc.native)) == before+1, p.journal(tc.native))
		})
	}
	t.Run("cold_compact", func(t *testing.T) {
		e := queueEdgeFixture(t)
		m := discoveredCodex(t, e)
		require.That(t, m.Phase == proto.PhaseCold && !m.ReadOnly, m)
		args := map[string]any{"session": m.Session, "target": map[string]any{
			"bindingEpoch": m.BindingEpoch, "phase": proto.PhaseLive, "selectionVersion": m.SelectionVersion,
		}}
		err := e.w.wait(e.w.send(proto.MethodSessionCompact, args), nil)
		resume, compact := e.cxCount(t, "thread/resume"), e.cxCount(t, "thread/compact/start")
		require.That(t, err != nil && err.Reason == "stale_binding" && resume == 0 && compact == 0, err, resume, compact)
	})
	t.Run("live_fork", func(t *testing.T) {
		e := queueEdgeFixture(t)
		s, v := codexForkSource(t, e)
		args := map[string]any{"session": v.Session, "entry": v.Entry, "target": map[string]any{
			"bindingEpoch": s.Meta.BindingEpoch + 1, "phase": s.Meta.Phase, "selectionVersion": s.Meta.SelectionVersion,
		}}
		err := e.w.wait(e.w.send(proto.MethodSessionFork, args), nil)
		checkCodexForkCalls(t, e, s.Meta.NativeID, 2, 0)
		require.That(t, err != nil && err.Reason == "stale_binding", err)
	})
}
