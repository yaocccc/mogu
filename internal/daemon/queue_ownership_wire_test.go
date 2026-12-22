//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestFollowUpStartsAfterSettlement(t *testing.T) {
	for index, path := range []string{"first", "secondary"} {
		for _, ack := range []string{"before", "after"} {
			t.Run(path+"/"+ack, func(t *testing.T) {
				p := piScenarioFixture(t, "Queues", index)
				p.hold()
				input := proto.SubmitParams{Session: p.h, RouteID: p.pi, ExpectedSelectionVersion: &p.v,
					OperationID: "second", Text: "/fixture-overlap", Intent: "followUp"}
				id := p.w.send(proto.MethodSessionSubmit, input)
				marker := func(name string) {
					t.Helper()
					p.observer.until(p.h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Name == name })
				}
				marker("second run started")
				accept := func() {
					t.Helper()
					p.emit(`{"type":"fixture_prompt_response","success":true,"data":{"disposition":"started"}}`)
					var op proto.OperationStatus
					p.w.mustWait(id, &op)
					require.That(t, op.OperationID == "second" && op.State == "accepted", op)
				}
				if ack == "before" {
					accept()
					m := p.w.snapshot(p.h).Meta
					require.That(t, slices.Contains(m.Intents, "followUp") && slices.Contains(m.Intents, "steer"), m.Intents)
					err := p.call(proto.MethodSessionAbort, proto.SessionRef{Session: p.h, Operation: "run"}, nil)
					require.That(t, err != nil && err.Reason == "stale_operation" && len(p.journal("abort")) == 0, err, p.journal("abort"))
					err = p.call(proto.MethodSessionAbort, proto.SessionRef{Session: p.h, BindingEpoch: &m.BindingEpoch}, nil)
					require.That(t, err == nil && len(p.journal("abort")) == 1, err, p.journal("abort"))
				} else {
					p.emit(`{"type":"agent_settled","aborted":true}`, `{"type":"fixture_marker","name":"second run ended"}`)
					marker("second run ended")
					accept()
				}
				var a, b proto.OperationStatus
				waitFor(t, 5*time.Second, "both terminal receipts", func() bool {
					a, b = p.op("run"), p.op("second")
					return a.Seq >= 8 && b.Seq >= 8
				})
				_, prompts := p.piCalls(t)
				require.That(t, slices.Equal(prompts, []string{"/controller-hold", "/fixture-overlap"}), prompts)
				require.That(t, a.State == "completed" && b.State == "failed" && b.Reason == "turn_failed" && p.w.snapshot(p.h).Meta.QueuePaused, a, b)
			})
		}
	}
}

func TestHandledDuringActiveTurn(t *testing.T) {
	for index, path := range []string{"first", "secondary"} {
		for _, fault := range []string{"", "accepted"} {
			t.Run(path+"/"+fault, func(t *testing.T) {
				p := piScenarioFixture(t, "Abort", index)
				p.hold()
				if fault != "" {
					daemon.InstallReviewFault(p.s, "handled", fault)
				}
				op, err := p.submit("handled", "steer", "/mogu-ui")
				if fault == "" {
					require.That(t, err == nil && op.State == "completed", op, err)
				} else {
					require.That(t, err != nil && err.Reason == "reconciliation_required", op, err)
				}
				p.awaitOp("handled", "completed")
				require.That(t, p.op("run").State == "accepted")
				p.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: p.h, Operation: "run"}, nil)
				p.awaitOp("run", "failed")
				_, inputs := p.piCalls(t)
				require.That(t, p.op("handled").State == "completed" && slices.Equal(inputs, []string{"/controller-hold", "/mogu-ui"}) &&
					len(p.journal("abort")) == 1, inputs, p.op("handled"))
			})
		}
	}
}

func TestWithdrawOnlySinceConfirmedClear(t *testing.T) {
	for index, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			p := piScenarioFixture(t, "Queues", index)
			p.hold()
			add := func(id string) {
				t.Helper()
				op, err := p.submit(id, "steer", "same")
				require.That(t, err == nil && op.State == "accepted", op, err)
			}
			add("consumed")
			add("withdrawn")
			p.emit(`{"type":"fixture_consume_steer"}`)
			p.check("consumed-one", func(s proto.Snapshot) bool {
				return s.Meta.Actions.Dequeue && slices.Equal(s.Meta.Steering, []string{"same"})
			})
			ref := proto.SessionRef{Session: p.h}
			q := callResult[proto.DequeueResult](p.w, proto.MethodSessionDequeue, ref)
			require.That(t, slices.Equal(q.Steering, []string{"same"}) && len(q.FollowUp) == 0, q)
			require.That(t, p.awaitOp("withdrawn", "failed").Reason == "dequeued")
			add("uncertain")
			require.NoError(t, os.WriteFile(filepath.Join(p.root, "clear-partial"), nil, 0600))
			p.w.fails(proto.CodeUnknown, proto.MethodSessionDequeue, ref)
			p.emit(`{"type":"agent_settled"}`)
			p.awaitOp("run", "completed")
			got := p.awaitOp("consumed", "completed")
			uncertain := p.op("uncertain")
			require.That(t, got.State == "completed" && uncertain.State == "accepted" && uncertain.Reason == "terminal_unknown", got, uncertain)
			_, inputs := p.piCalls(t)
			require.That(t, len(p.journal("clear_queue")) == 2 && slices.Equal(inputs, []string{"/controller-hold", "same", "same", "same"}), inputs)
		})
	}
}
