//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

const piOverlapRequest = `{"type":"extension_ui_request","id":"repeat","method":"confirm","title":"Approve?"}`

func TestPiDialogOverlapWire(t *testing.T) {
	t.Parallel()
	const changed = `{"type":"extension_ui_request","id":"repeat","method":"confirm","title":"Delete?"}`
	for index, path := range []string{"first", "secondary"} {
		cases := []struct {
			name string
			more []string
		}{
			{"changed", []string{changed}},
			{"identical", []string{piOverlapRequest}},
			{"changed-third", []string{changed, piOverlapRequest}},
			{"identical-third", []string{piOverlapRequest, piOverlapRequest}},
		}
		if index == 0 {
			cases = cases[:1]
		}
		for _, tc := range cases {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				p := piScenarioFixture(t, "Dialogs", index)
				p.hold()
				p.emit(piOverlapRequest)
				first := p.check("pending", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta.Dialogs[0]
				require.That(t, first.ID != "" && first.ID != "repeat" && first.BindingEpoch != 0, first)

				// Fence the entire burst before trying any answer. A reply between
				// requests could turn the third event into legitimate sequential reuse.
				p.emit(append(tc.more, `{"type":"fixture_marker","name":"after overlap"}`)...)
				after := p.check("after overlap", func(s proto.Snapshot) bool {
					return s.Meta.Name == "after overlap" || s.Meta.Phase == proto.PhaseFailed
				}).Meta
				// The controller may invalidate the binding. Only require withdrawal
				// and safe rejection, not a particular operation outcome or error code.
				if len(after.Dialogs) != 0 {
					t.Errorf("ambiguous approval still pushed: %d pending, first token retained=%t", len(after.Dialogs), after.Dialogs[0].ID == first.ID)
				}
				try := func(d proto.Dialog) {
					t.Helper()
					answer := proto.DialogResponse{Session: p.h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Confirmed: new(true)}
					if err := p.observer.wait(p.observer.send(proto.MethodSessionDialog, answer), nil); err == nil {
						t.Errorf("accepted ambiguous approval (original token=%t)", d.ID == first.ID)
					}
				}
				try(first)
				for _, d := range after.Dialogs {
					if d.ID != first.ID {
						try(d)
					}
				}
				p.stop()
				replies := p.journal("extension_ui_response")
				require.That(t, len(replies) == 0, "ambiguous approval reached Pi", replies)
			})
		}
		t.Run(path+"/scope-and-settlement", func(t *testing.T) {
			t.Parallel()
			const other = `{"type":"extension_ui_request","id":"other","method":"confirm","title":"Other?"}`
			p := piScenarioFixture(t, "Dialogs", index)
			p.hold()
			p.emit(piOverlapRequest)
			first := p.check("pending", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta.Dialogs[0]
			// Exercise both orderings: the unrelated grant may already be pending.
			var otherID string
			if index == 0 {
				p.emit(other)
				both := p.check("both", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 2 })
				otherID = both.Meta.Dialogs[1].ID
			}
			p.emit(changed)
			if index == 1 {
				p.check("withdrawn", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 0 })
				p.emit(other)
			}
			unrelated := p.check("other only", func(s proto.Snapshot) bool {
				return len(s.Meta.Dialogs) == 1 && s.Meta.Dialogs[0].Title == "Other?"
			}).Meta.Dialogs[0]
			if index == 0 {
				require.That(t, unrelated.ID == otherID, "unrelated occurrence replaced")
			}
			p.emit(piOverlapRequest, `{"type":"fixture_marker","name":"still fenced"}`)
			left := p.check("still fenced", func(s proto.Snapshot) bool { return s.Meta.Name == "still fenced" }).Meta.Dialogs
			require.That(t, len(left) == 1 && left[0].ID == unrelated.ID, left)
			p.w.call(proto.MethodSessionDialog, proto.DialogResponse{Session: p.h, Dialog: unrelated.ID, BindingEpoch: &unrelated.BindingEpoch, Confirmed: new(false)}, nil)
			p.check("other answered", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 0 })

			p.emit(`{"type":"agent_settled"}`, `{"type":"agent_start"}`, piOverlapRequest)
			fresh := p.check("new run", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta.Dialogs[0]
			require.That(t, fresh.ID != first.ID && fresh.BindingEpoch == first.BindingEpoch, fresh)
			p.observer.fails(proto.CodeNotFound, proto.MethodSessionDialog, proto.DialogResponse{Session: p.h, Dialog: first.ID, BindingEpoch: &first.BindingEpoch, Confirmed: new(true)})
			p.w.call(proto.MethodSessionDialog, proto.DialogResponse{Session: p.h, Dialog: fresh.ID, BindingEpoch: &fresh.BindingEpoch, Confirmed: new(true)}, nil)
			p.check("fresh answered", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 0 })
			p.stop()
			replies := p.journal("extension_ui_response")
			require.That(t, len(replies) == 2 && replies[0]["id"] == "other" && replies[0]["confirmed"] == false &&
				replies[1]["id"] == "repeat" && replies[1]["confirmed"] == true, replies)
		})
	}
}

func TestPiDialogRevokedReuseWire(t *testing.T) {
	t.Parallel()
	for index, path := range []string{"first", "secondary"} {
		t.Run(path+"/rejected-abort", func(t *testing.T) {
			t.Parallel()
			p := piScenarioFixture(t, "Dialogs", index)
			p.hold()
			p.emit(piOverlapRequest)
			first := p.check("pending", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta.Dialogs[0]
			require.NoError(t, os.WriteFile(filepath.Join(p.root, "reject-abort"), nil, 0600))
			err := p.call(proto.MethodSessionAbort, proto.SessionRef{Session: p.h, BindingEpoch: &first.BindingEpoch}, nil)
			require.That(t, err != nil && len(p.journal("abort")) == 1, "expected native abort rejection", err)
			p.check("revoked", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 0 })
			checkRevokedPiReuse(t, p, first, piOverlapRequest)
		})
	}
	t.Run("controller/interleaved", func(t *testing.T) {
		t.Parallel()
		const other = `{"type":"extension_ui_request","id":"other","method":"confirm","title":"Other?"}`
		p := piScenarioFixture(t, "Dialogs", 1)
		p.hold()
		p.emit(piOverlapRequest, other)
		both := p.check("both", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 2 }).Meta.Dialogs
		require.That(t, both[1].Title == "Other?", both)
		p.emit(piOverlapRequest)
		p.check("binding revoked both", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 0 })
		checkRevokedPiReuse(t, p, both[1], other)
	})
}

func checkRevokedPiReuse(t *testing.T, p *piScenarioRun, first proto.Dialog, request string) {
	t.Helper()
	p.emit(request, `{"type":"fixture_marker","name":"after revocation"}`)
	left := p.check("after revocation", func(s proto.Snapshot) bool { return s.Meta.Name == "after revocation" }).Meta.Dialogs
	if len(left) != 0 {
		t.Errorf("revoked native ID reissued: %d pending", len(left))
	}
	for _, d := range append([]proto.Dialog{first}, left...) {
		answer := proto.DialogResponse{Session: p.h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Confirmed: new(true)}
		if err := p.observer.wait(p.observer.send(proto.MethodSessionDialog, answer), nil); err == nil {
			t.Errorf("accepted revoked approval (original token=%t)", d.ID == first.ID)
		}
	}
	p.stop()
	require.That(t, len(p.journal("extension_ui_response")) == 0, "revoked approval reached Pi")
}

func TestPiDialogOverlapIdleWire(t *testing.T) {
	t.Parallel()
	for index, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			p := piScenarioFixture(t, "Dialogs", index)
			p.turn("before", "before overlap")
			p.emit(piOverlapRequest)
			p.check("pending", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 })
			p.emit(piOverlapRequest, `{"type":"fixture_marker","name":"withdrawn"}`)
			after := p.check("withdrawn", func(s proto.Snapshot) bool { return s.Meta.Name == "withdrawn" })
			require.That(t, len(after.Meta.Dialogs) == 0)
			// Non-forced close exercises the idle proof synchronously. The fake
			// reports idle, but the withdrawn native requests are unresolved.
			close := proto.SessionCloseParams{Session: p.h}
			p.w.fails(proto.CodeBusy, proto.MethodSessionClose, close)
			p.emit(`{"type":"agent_start"}`, `{"type":"agent_settled"}`, `{"type":"fixture_marker","name":"settled"}`)
			p.check("settled", func(s proto.Snapshot) bool { return s.Meta.Name == "settled" && !s.Meta.Busy })
			p.w.call(proto.MethodSessionClose, close, nil)
		})
	}
}

func TestPiDialogSequentialReuseWire(t *testing.T) {
	t.Parallel()
	for index, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			p := piScenarioFixture(t, "Dialogs", index)
			p.hold()
			ask := func(label string) proto.Dialog {
				p.emit(piOverlapRequest)
				return p.check(label, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta.Dialogs[0]
			}
			first := ask("first")
			require.That(t, first.ID != "" && first.ID != "repeat" && first.BindingEpoch != 0, first)
			answer := proto.DialogResponse{Session: p.h, Dialog: first.ID, BindingEpoch: &first.BindingEpoch, Confirmed: new(false)}
			p.w.call(proto.MethodSessionDialog, answer, nil)
			p.check("first withdrawn", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 0 })
			second := ask("second")
			require.That(t, second.ID != "" && second.ID != "repeat" && second.ID != first.ID && second.BindingEpoch == first.BindingEpoch, second)
			p.observer.fails(proto.CodeNotFound, proto.MethodSessionDialog, answer)
			answer.Dialog, answer.Confirmed = second.ID, new(true)
			p.observer.call(proto.MethodSessionDialog, answer, nil)
			p.check("second withdrawn", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 0 })
			p.emit(`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"settled"}]}}`, `{"type":"agent_settled"}`)
			p.awaitOp("run", "completed")
			replies := p.journal("extension_ui_response")
			require.That(t, len(replies) == 2 && replies[0]["id"] == "repeat" && replies[0]["confirmed"] == false &&
				replies[1]["id"] == "repeat" && replies[1]["confirmed"] == true, replies)
		})
	}
}
