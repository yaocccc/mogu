//go:build linux

package daemon_test

import (
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPiLiveSelectionProof(t *testing.T) {
	p := parityFixture(t, "Commands", 1)
	p.turn("first", "first")
	m := p.turnAt("second", "second", 3, "live-3/0").Meta
	require.That(t, m.Thinking == "medium", m)
	p.ownerCommands(m)
	p.w.call(proto.MethodSessionCompact, proto.CompactParams{Session: p.h, Target: observedOwner(m)}, nil)
	// A repeated notification is not a change. Wait for a following name
	// event to know it reached the same writer before the next listing.
	p.emit(`{"type":"thinking_level_changed","level":"medium"}`, `{"type":"session_info_changed","name":"unchanged"}`)
	p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Name == "unchanged" })
	p.ownerCommands(m)
	before := len(p.journal("get_commands"))
	p.emit(`{"type":"thinking_level_changed","level":"low"}`)
	changed := p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Thinking == "low" }).Meta
	requirePiFenced(p.w, p.h)
	require.That(t, !changed.Actions.Commands && !changed.Actions.Compact && changed.SelectionVersion == m.SelectionVersion &&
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
			p := parityFixture(t, "Commands", 1)
			m := p.turn("first", "first").Meta
			route := p.pi
			if tc.second {
				route = p.second
			}
			v := localInput(m, route, "certify", "certify")
			v.Thinking = tc.thinking
			require.That(t, p.local(v).State == "accepted")
			p.awaitOp(v.OperationID, "completed")
			ready := p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool {
				return !s.Meta.Busy && s.Meta.Actions.Commands && s.Meta.Actions.Compact && len(s.Items) == 4
			}).Meta
			require.That(t, ready.SelectedRoute == route && ready.Thinking == tc.thinking, ready)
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
				live.SelectionVersion == cold.SelectionVersion && len(p.journal("start")) == 2 &&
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
