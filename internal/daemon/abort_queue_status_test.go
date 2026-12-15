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
)

func TestAbortQueueStatus(t *testing.T) {
	for _, intent := range []string{"steer", "followUp"} {
		t.Run(intent, func(t *testing.T) {
			e := queueEdgeFixture(t)
			m := openEdgePi(e)
			h, v := m.Session, m.SelectionVersion
			e.submit(h, e.pi, "run", "/fixture-hold", v, "accepted")
			input := proto.SubmitParams{
				Session: h, RouteID: e.pi, ExpectedSelectionVersion: &v,
				OperationID: "native", Intent: intent, Text: "keep this text",
			}
			op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, input)
			require.That(t, op.State == "accepted", op)
			var wantSteer, wantFollow []string
			if intent == "followUp" {
				wantFollow = []string{input.Text}
				s := e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 })
				edgeAnswer(e.w, h, s.Meta.Dialogs[0])
			} else {
				wantSteer = []string{input.Text}
			}
			matchesQueue := func(steer, follow []string) bool {
				return slices.Equal(steer, wantSteer) && slices.Equal(follow, wantFollow)
			}
			m = e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
				m := s.Meta
				return m.Busy && m.Working.Active && len(m.Dialogs) == 0 &&
					len(m.PendingOperations) == 2 && matchesQueue(m.Steering, m.FollowUp)
			}).Meta
			// Like Esc with two accepted inputs, target the binding, not one operation.
			require.That(t, m.BindingEpoch != 0, "missing Pi binding epoch")
			stop := proto.SessionRef{Session: h, BindingEpoch: &m.BindingEpoch}
			if intent == "steer" {
				reject := filepath.Join(e.root, "reject-abort")
				require.NoError(t, os.WriteFile(reject, nil, 0600))
				err := e.w.wait(e.w.send(proto.MethodSessionAbort, stop), nil)
				active := e.w.snapshot(h).Meta
				require.That(t, err != nil && active.Busy && active.Status == proto.StatusWorking, err, active)
				require.NoError(t, os.Remove(reject))
			}
			e.w.call(proto.MethodSessionAbort, stop, nil)
			waitFor(t, 3*time.Second, "idle snapshot and live row with paused Pi queue", func() bool {
				m = e.w.snapshot(h).Meta
				if m.Busy || m.Working.Active || m.Status != proto.StatusIdle || !m.QueuePaused {
					return false
				}
				rows := liveList(e.w)
				return len(rows) == 1 && rows[0].Session == h && rows[0].Status == proto.StatusIdle
			})
			require.That(t, matchesQueue(m.Steering, m.FollowUp), m.Steering, m.FollowUp)
			for _, id := range []string{"run", "native"} {
				require.That(t, slices.ContainsFunc(m.PendingOperations, func(o proto.OperationStatus) bool {
					return o.OperationID == id && o.State == "accepted"
				}), id, m.PendingOperations)
			}

			// Idle is not permission to steer, resume, or start another turn.
			ref := proto.SessionRef{Session: h}
			for _, stale := range []string{"steer", "followUp"} {
				require.That(t, !slices.Contains(m.Intents, stale), m.Intents)
				p := input
				p.OperationID, p.Intent, p.Text = "stale-"+stale, stale, "must not steer"
				e.w.fails(proto.CodeUnavailable, proto.MethodSessionSubmit, p)
			}
			e.submit(h, e.pi, "later", "must not run", v, "queued")
			e.w.fails(proto.CodeUnavailable, proto.MethodSessionResumePending, ref)
			e.w.call(proto.MethodSessionCancelPending, proto.OperationRef{Session: h, OperationID: "later"}, nil)

			d := callResult[proto.DequeueResult](e.w, proto.MethodSessionDequeue, ref)
			require.That(t, matchesQueue(d.Steering, d.FollowUp), d)
			run, native := e.await(t, "run", "failed"), e.await(t, "native", "failed")
			require.That(t, run.Reason == "turn_failed" && native.Reason == "dequeued", run, native)
			e.submitNext(h, "fresh", "fresh", v)
			e.await(t, "fresh", "completed")
			require.That(t, e.op("run") == run && e.op("native") == native, "fresh turn changed old receipts")
			_, prompts := e.piCalls(t)
			require.That(t, slices.Equal(prompts, []string{"/fixture-hold", input.Text, "fresh"}), prompts)
		})
	}
}
