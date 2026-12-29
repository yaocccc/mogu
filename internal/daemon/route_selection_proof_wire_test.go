//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPiLiveSettingsProof(t *testing.T) {
	p := piScenarioFixture(t, "Commands", 1)
	p.turn("first", "first")
	m := p.turnAt("second", "second", 3).Meta
	require.That(t, m.Thinking == "medium", m)
	p.ownerCommands(m)
	p.w.call(proto.MethodSessionCompact, proto.CompactParams{Session: p.h, Target: observedOwner(m)}, nil)
	// A repeated notification is not a change. Wait for a following name
	// event to know it reached the same writer before the next listing.
	p.emit(`{"type":"thinking_level_changed","level":"medium"}`, `{"type":"session_info_changed","name":"unchanged"}`)
	p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.NativeName == "unchanged" })
	p.ownerCommands(m)
	before := len(p.journal("get_commands"))
	p.emit(`{"type":"thinking_level_changed","level":"low"}`)
	changed := p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Thinking == "low" }).Meta
	requirePiFenced(p.w, p.h)
	require.That(t, !changed.Actions.Commands && !changed.Actions.Compact && changed.ActiveRoute == "" && changed.ActiveThinking == "" && changed.BindingEpoch == m.BindingEpoch &&
		len(p.journal("get_commands")) == before && len(p.journal("compact")) == 1, changed)
}

func TestPiSubmitResumeProof(t *testing.T) {
	for _, tc := range []struct {
		name, thinking string
		second         bool
	}{
		{"model drift", "medium", true},
		{"thinking drift", "high", false},
		{"unchanged", "medium", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Preview admits images; only the resumed writer knows it cannot.
			t.Setenv("MOGU_TEST_PI_TEXT_ONLY", "1")
			p := piScenarioFixture(t, "Commands", 1)
			m := p.turn("first", "first").Meta
			route, model := p.pi, "fixture-model"
			if tc.second {
				route, model = p.second, "fixture-second"
			}
			v := localInput(m, route, "certify", "certify")
			v.Thinking = tc.thinking
			require.That(t, p.local(v).State == "accepted")
			p.awaitOp(v.OperationID, "completed")
			ready := p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool {
				return !s.Meta.Busy && s.Meta.Actions.Commands && s.Meta.Actions.Compact && len(s.Items) == 4
			}).Meta
			require.That(t, ready.Model.ID == model && ready.Thinking == tc.thinking, ready)
			p.ownerCommands(ready)
			p.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h}, nil)
			cold := p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool {
				return s.Meta.Phase == proto.PhaseCold && s.Meta.Actions.Commands
			}).Meta

			bad := localInput(cold, route, "image", "do not send")
			bad.Thinking = tc.thinking
			bad.Images = []view.Image{{MimeType: "image/png", Data: journeyPNG}}
			op := p.local(bad)
			require.That(t, op.State == "failed" && op.Reason == "unsupported_images", op)
			live := p.w.snapshot(p.h).Meta
			_, sent := p.piCalls(t)
			require.That(t, live.Phase == proto.PhaseLive && live.Model.ID == "fixture-model" && live.Thinking == "medium" &&
				len(p.journal("start")) == 2 &&
				slices.Equal(sent, []string{"first", "certify"}), live, sent)
			if route == p.pi && tc.thinking == live.Thinking {
				p.ownerCommands(live)
				return
			}
			before := len(p.journal("get_commands"))
			requirePiFenced(p.w, p.h)
			p.w.fails(proto.CodeUnavailable, proto.MethodSessionCompact, proto.CompactParams{Session: p.h})
			require.That(t, len(p.journal("get_commands")) == before && len(p.journal("compact")) == 0)
		})
	}
}

func TestPiResumeProofCompactRejectsAmbiguousState(t *testing.T) {
	for _, tc := range []struct {
		name  string
		proxy string
		allow bool
	}{
		{
			name:  "matched",
			proxy: `{"state":{"model":{"provider":"test","id":"fixture-second"},"thinkingLevel":"medium"}}`,
			allow: true,
		},
		{
			name:  "mismatched",
			proxy: `{"state":{"model":{"provider":"test","id":"fixture-model"},"thinkingLevel":"medium"}}`,
		},
		{
			name:  "conflict_model_id",
			proxy: `{"state":{"model":{"provider":"test","id":"fixture-model","ID":"fixture-second"},"thinkingLevel":"medium"}}`,
		},
		{
			name:  "conflict_model_object",
			proxy: `{"state":{"model":{"provider":"test","id":"fixture-model"},"Model":{"id":"fixture-second"},"thinkingLevel":"medium"}}`,
		},
		{
			name:  "conflict_model_provider",
			proxy: `{"state":{"model":{"provider":"other","Provider":"test","id":"fixture-second"},"thinkingLevel":"medium"}}`,
		},
		{
			name:  "conflict_thinking",
			proxy: `{"state":{"model":{"provider":"test","id":"fixture-second"},"thinkingLevel":"high","ThinkingLevel":"medium"}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MOGU_TEST_RPC_OVERRIDES", "1")
			p := piScenarioFixture(t, "Commands", 1)
			m := p.turn("first", "first").Meta
			v := localInput(m, p.second, "certify", "certify")
			v.Thinking = "medium"
			require.That(t, p.local(v).State == "accepted")
			p.awaitOp(v.OperationID, "completed")
			ready := p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool {
				return !s.Meta.Busy && s.Meta.Model.ID == "fixture-second" && s.Meta.Thinking == "medium" && s.Meta.Actions.Compact && len(s.Items) == 4
			}).Meta
			logicalID := ready.LogicalID

			// Restart daemon so the session reopens cold with persisted settings proof.
			p.stop()
			restartEdge(t, &p.edgeFixture)
			require.NoError(t, os.WriteFile(filepath.Join(p.root, "proxy.json"), []byte(tc.proxy), 0600))

			opened := callResult[proto.SessionOpened](p.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logicalID})
			h := opened.Session.Session
			cold := p.w.snapshot(h).Meta
			require.That(t, cold.Phase == proto.PhaseCold && cold.Actions.Commands && !cold.Actions.Compact, cold)

			coldErr := p.w.wait(p.w.send(proto.MethodSessionCompact, proto.CompactParams{Session: h, Target: observedOwner(cold)}), nil)
			require.That(t, coldErr != nil && coldErr.Code == proto.CodeUnavailable && coldErr.Reason == "writer_inactive" &&
				len(p.journal("start")) == 1 && len(p.journal("compact")) == 0, coldErr)

			// Resume the writer via session.commands so verifyResumedSettings inspects the live state.
			p.w.call(proto.MethodSessionCommands, proto.SessionRef{Session: h, Target: observedOwner(cold)}, nil)
			live := p.w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
				return s.Meta.Phase == proto.PhaseLive
			}).Meta
			err := p.w.wait(p.w.send(proto.MethodSessionCompact, proto.CompactParams{Session: h, Target: observedOwner(live)}), nil)
			after := p.w.snapshot(h).Meta
			compacts := len(p.journal("compact"))
			if tc.allow {
				require.That(t, err == nil && after.Actions.Compact && compacts == 1, err, after, compacts)
				return
			}
			require.That(t, err != nil && err.Code == proto.CodeUnavailable && !after.Actions.Compact && compacts == 0, err, after, compacts)
		})
	}
}
