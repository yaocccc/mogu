//go:build linux

package daemon_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func observedOwner(m proto.SessionMeta) *proto.ActionTarget {
	return &proto.ActionTarget{Phase: m.Phase, BindingEpoch: m.BindingEpoch}
}

func (p *piScenarioRun) ownerCommands(m proto.SessionMeta) {
	p.t.Helper()
	before := len(p.journal("get_commands"))
	got := callResult[proto.CommandsResult](p.w, proto.MethodSessionCommands, proto.SessionRef{Session: p.h, Target: observedOwner(m)})
	require.That(p.t, slices.Equal(got.Commands, []proto.Command{{Name: "fixture-command", Source: "extension"}}) &&
		len(p.journal("get_commands")) == before+1, "native command listing", got)
}

func TestPiCommandsPreviewWire(t *testing.T) {
	p := piScenarioDaemon(t, "Commands", 1)
	rows := callResult[proto.ModelsPreviewResult](p.w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: p.root}).Routes
	require.That(t, len(rows) > 0 && rows[0].CommandPreview && len(p.journal("start")) == 0, rows)
	// Validation and launch must resolve ".." like session.new, not walk
	// through the symlink to a different project's extensions.
	link := filepath.Join(p.root, "link")
	require.NoError(t, os.Symlink(t.TempDir(), link))
	v := proto.CommandsPreviewParams{BackendID: p.owner.ID, Cwd: link + "/.."}
	got := callResult[proto.CommandsResult](p.w, proto.MethodCommandsPreview, v)
	require.That(t, slices.Equal(got.Commands, []proto.Command{{Name: "fixture-command", Source: "extension"}}), got)
	v.BackendID = "missing"
	p.w.fails(proto.CodeUnavailable, proto.MethodCommandsPreview, v)
	v.BackendID, v.Cwd = p.owner.ID, "."
	p.w.fails(proto.CodeBadRequest, proto.MethodCommandsPreview, v)
	starts := p.journal("start")
	require.That(t, len(starts) == 1 && starts[0]["cwd"] == p.root && starts[0]["previewAgent"] == p.owner.Root &&
		len(p.journal("get_commands")) == 1 && len(p.journal("prompt")) == 0, starts)
}

func TestPiCommandsRequireCurrentWriter(t *testing.T) {
	t.Setenv("MOGU_TEST_PI_TEXT_ONLY", "1")
	p := piScenarioFixture(t, "Commands", 1)
	first := p.turn("first", "first").Meta
	require.That(t, first.Actions.Commands, first)
	p.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h}, nil)
	cold := p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Phase == proto.PhaseCold
	}).Meta
	bad := localInput(cold, p.pi, "image", "not sent")
	bad.Images = []view.Image{{MimeType: "image/png", Data: journeyPNG}}
	op := p.local(bad)
	require.That(t, op.State == "failed" && op.Reason == "unsupported_images", op)
	live := p.w.snapshot(p.h).Meta
	require.That(t, live.Phase == proto.PhaseLive && live.BindingEpoch != first.BindingEpoch && !live.Actions.Commands, live)
	requirePiFenced(p.w, p.h)
	require.That(t, len(p.journal("get_commands")) == 0 && len(p.journal("prompt")) == 1)
}

func TestPiRunningOwnerCommands(t *testing.T) {
	p := piScenarioFixture(t, "Commands", 0)
	p.turn("first", "first")
	p.hold()
	m := p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Busy && s.Meta.Actions.Commands
	}).Meta
	require.That(t, !m.Actions.Compact, m.Actions)
	p.ownerCommands(m)
}

func TestPiDraftOwnerActionsWire(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			p := piDraftScenarioFixture(t, "Commands", i)
			m := p.w.snapshot(p.h).Meta
			before := len(p.journal("get_commands"))
			p.observer.fails(proto.CodeUnavailable, proto.MethodSessionCommands, proto.SessionRef{Session: p.h})
			p.observer.fails(proto.CodeUnavailable, proto.MethodSessionCompact, proto.CompactParams{Session: p.h, Instructions: "denied"})
			require.That(t, !m.Actions.Compact && !m.Actions.CompactInstructions, m.Actions)
			p.w.fails(proto.CodeUnavailable, proto.MethodSessionCompact, proto.CompactParams{Session: p.h, Target: observedOwner(m)})
			require.That(t, len(p.journal("get_commands")) == before && len(p.journal("compact")) == 0)
			p.ownerCommands(m)
			_, sent := p.piCalls(t)
			require.That(t, len(sent) == 0 && p.creationReceipt().State == "creating" && len(p.journal("start")) == 1, sent)
		})
	}
}

func TestPiCertifiedOwnerActionsWire(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			p := piScenarioFixture(t, "Commands", i)
			// The first turn has no durable settings proof. The same live
			// writer can list commands, but compact still needs a proof.
			m := p.turn("first", "first").Meta
			require.That(t, m.Actions.Commands && !m.Actions.Compact, m.Actions)
			p.ownerCommands(m)
			before := len(p.journal("get_commands"))
			p.w.fails(proto.CodeUnavailable, proto.MethodSessionCompact, proto.CompactParams{Session: p.h})
			require.That(t, len(p.journal("get_commands")) == before && len(p.journal("compact")) == 0)
			v := localInput(m, p.second, "changed", "switch")
			v.Thinking = "high"
			op := callResult[proto.OperationStatus](p.w, proto.MethodSessionSubmit, v)
			require.That(t, op.State == "accepted", op)
			p.awaitOp(v.OperationID, "completed")
			ready := p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool {
				return !s.Meta.Busy && s.Meta.Actions.Commands && s.Meta.Actions.CompactInstructions && len(s.Items) == 4
			}).Meta
			require.That(t, ready.Model.ID == "fixture-second" && ready.Thinking == "high", ready)
			p.ownerCommands(ready)
			var pending []uint64
			for n := range 16 {
				pending = append(pending, p.w.send(proto.MethodSessionCompact, proto.CompactParams{
					Session: p.h, Target: observedOwner(ready), Instructions: fmt.Sprint(n),
				}))
			}
			var accepted []string
			for n, id := range pending {
				if err := p.w.wait(id, nil); err == nil {
					accepted = append(accepted, fmt.Sprint(n))
				} else {
					require.Thatf(t, err.Code == proto.CodeBusy, "overlapping compact %d returned %v instead of busy", n, err)
				}
			}
			require.That(t, len(accepted) >= 1, "at least one compaction must succeed")
			p.w.events = nil
			p.w.call(proto.MethodSessionCompact, proto.CompactParams{
				Session: p.h, Target: observedOwner(ready), Instructions: "keep exact  spaces\nand case",
			}, nil)
			var sawCompacting, lastCompacting bool
			for _, patch := range decodedWireEvents[proto.Patch](t, p.w.events, proto.EventSessionPatch) {
				if patch.Session == p.h && patch.Meta != nil {
					if patch.Meta.Compacting {
						sawCompacting = true
					}
					lastCompacting = patch.Meta.Compacting
				}
			}
			require.That(t, sawCompacting && !lastCompacting, "explicit compaction did not enter and release compacting state", sawCompacting, lastCompacting)
			accepted = append(accepted, "keep exact  spaces\nand case")
			cs := p.journal("compact")
			require.That(t, len(cs) == len(accepted), "missing or extra compaction", len(cs), len(accepted), cs)
			for n, c := range cs {
				require.That(t, c["customInstructions"] == accepted[n], n, c, accepted[n])
			}
			p.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h}, nil)
			cold := p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool {
				return s.Meta.Phase == proto.PhaseCold && s.Meta.Actions.Commands
			}).Meta
			require.That(t, !cold.Actions.Compact && !cold.Actions.CompactInstructions && cold.Actions.Fork &&
				len(p.journal("start")) == 1 && cold.NativeID == m.NativeID, cold)
			coldCompactErr := p.w.wait(p.w.send(proto.MethodSessionCompact, proto.CompactParams{Session: p.h, Target: observedOwner(cold)}), nil)
			require.That(t, coldCompactErr != nil && coldCompactErr.Code == proto.CodeUnavailable && coldCompactErr.Reason == "writer_inactive", coldCompactErr)
			require.That(t, len(p.journal("start")) == 1, "cold compact restarted the cold writer")
			p.w.fails(proto.CodeUnavailable, proto.MethodSessionCommands, proto.SessionRef{Session: p.h, Target: observedOwner(ready)})
			require.That(t, len(p.journal("start")) == 1, "stale live command restarted the cold writer")
			// This fixture deliberately drops native settings on restart. A
			// listing may open it, but the observed drift must revoke reuse.
			got := callResult[proto.CommandsResult](p.w, proto.MethodSessionCommands, proto.SessionRef{Session: p.h, Target: observedOwner(cold)})
			require.That(t, len(got.Commands) == 1 && got.Commands[0].Name == "fixture-command", got)
			p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool {
				return s.Meta.Phase == proto.PhaseLive && s.Meta.NativeID == cold.NativeID &&
					s.Meta.Model.ID == "fixture-model" && !s.Meta.Actions.Compact && !s.Meta.Actions.Commands
			})
			before = len(p.journal("get_commands"))
			requirePiFenced(p.w, p.h)
			_, sent := p.piCalls(t)
			require.That(t, len(p.journal("get_commands")) == before && len(p.journal("start")) == 2 && slices.Equal(sent, []string{"first", "switch"}), sent)
		})
	}
}

// session.models also reports the enabledModels subset.
func TestSessionModelsScoped(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	m := callResult[proto.ModelsResult](a, proto.MethodSessionModels, proto.SessionRef{Session: i.Session})
	require.Thatf(t, len(m.Routes) == 2 && len(m.Models) == 2 && m.Scoped == nil, "unscoped: %+v", m)
	writeJSON(t, filepath.Join(f.agent, "settings.json"), map[string]any{"enabledModels": []string{"test/*second:high"}})
	a.call(proto.MethodSessionModels, proto.SessionRef{Session: i.Session}, &m)
	require.Thatf(t, len(m.Routes) == 1 && m.Routes[0].Model == "fixture-second" && len(m.Models) == 2 && len(m.Scoped) == 1 && m.Scoped[0] == (view.ModelInfo{ID: "fixture-second", Name: "fixture-second", Provider: "test", ContextWindow: 200000}), "scoped: %+v", m)
}

func TestPiRouteInputsWire(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		for _, images := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/images=%v", path, images), func(t *testing.T) {
				if !images {
					t.Setenv("MOGU_TEST_PI_TEXT_ONLY", "1")
				}
				p := piScenarioFixture(t, "Model", i)
				m := p.w.snapshot(p.h).Meta
				rows := callResult[proto.ModelsResult](p.w, proto.MethodSessionModels, proto.SessionRef{Session: p.h}).Routes
				n := slices.IndexFunc(rows, func(r proto.ModelRoute) bool { return r.RouteID == p.second })
				require.That(t, n >= 0 && rows[n].Available && rows[n].Images == images &&
					slices.Contains(rows[n].Thinking, "high") && !slices.Contains(rows[n].Thinking, "minimal"), rows)
				// Startup may explicitly select the first route before get_state.
				models, levels := len(p.journal("set_model")), len(p.journal("set_thinking_level"))
				v := localInput(m, p.second, "image", "with image")
				v.Thinking = "high"
				v.Images = []view.Image{{MimeType: "image/png", Data: "AQID"}}
				reject := func(bad proto.SubmitParams, reason string) {
					t.Helper()
					err := p.w.wait(p.w.send(proto.MethodSessionSubmit, bad), nil)
					require.That(t, err != nil && err.Reason == reason, err)
					p.w.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: bad.OperationID})
					_, sent := p.piCalls(t)
					require.That(t, len(sent) == 0 && len(p.journal("set_model")) == models && len(p.journal("set_thinking_level")) == levels, sent)
				}
				invalid := v
				invalid.OperationID, invalid.Thinking, invalid.Images = "bad-level", "minimal", nil
				reject(invalid, "unsupported_thinking")
				if !images {
					reject(v, "unsupported_images")
					return
				}
				op := callResult[proto.OperationStatus](p.w, proto.MethodSessionSubmit, v)
				require.That(t, op.State == "accepted", op)
				p.awaitOp(v.OperationID, "completed")
				again := callResult[proto.OperationStatus](p.w, proto.MethodSessionSubmit, v)
				require.That(t, again.State == "completed" && again.OperationID == v.OperationID && again.RouteID == v.RouteID, again)
				applied := p.journal("settings_at_prompt")
				require.That(t, len(applied) == 1 && applied[0]["model"] == "fixture-second" && applied[0]["thinking"] == "high" &&
					len(p.journal("set_model")) == models+1 && len(p.journal("set_thinking_level")) == levels+1, applied)
				prompts := p.journal("prompt")
				require.That(t, len(prompts) == 1 && prompts[0]["message"] == v.Text &&
					stringify(prompts[0]["images"]) == `[{"data":"AQID","mimeType":"image/png","type":"image"}]`, prompts)
				s := p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy && len(s.Items) == 2 })
				require.That(t, s.Items[0].Text == v.Text+" [image1]" && slices.Equal(s.Items[0].Images, v.Images) &&
					s.Meta.Thinking == "high" && s.Meta.Model.ID == "fixture-second", s)
			})
		}
	}
}
