//go:build linux

package daemon_test

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestNestedMessageWire(t *testing.T) {
	for index, name := range []string{"direct", "controller"} {
		t.Run(name, func(t *testing.T) {
			p := parityFixture(t, "Workers", index)
			p.hold()
			const args = `{"tasks":[{"mode":"implement","title":"Inspect cards","objective":"Inspect cards.go"}]}`
			const details = `{"kind":"worker-ui","batchId":"inspect","total":1,"status":"completed","completed":1,"tasks":[{"index":0,"mode":"implement","title":"Inspect cards","objective":"Inspect cards.go","modelId":"test/fixture-worker","status":"completed","transcript":{"version":1,"id":"` + tDone + `"}}]}`
			const result = `"content":[{"type":"text","text":"Cards inspected"}],"details":` + details
			p.emit(
				`{"type":"message_end","message":{"role":"assistant","stopReason":"toolUse","content":[{"type":"toolCall","id":"parent","name":"worker","arguments":`+args+`}]}}`,
				`{"type":"tool_execution_start","toolCallId":"parent","toolName":"worker","args":`+args+`}`,
				`{"type":"message_end","message":{"role":"toolResult","parentToolCallId":"parent","toolCallId":"child-read-1","toolName":"read","content":[{"type":"text","text":"WORKER_CHILD_TOOL_OUTPUT"}]}}`,
				`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Reviewing"}}`,
			)
			check := func(label string, ready func(proto.Snapshot) bool) proto.Snapshot {
				t.Helper()
				s := p.check(label, ready)
				for _, patch := range p.changes {
					if bytes.Contains(patch, []byte("child-read-1")) || bytes.Contains(patch, []byte("WORKER_CHILD_TOOL_OUTPUT")) {
						t.Errorf("%s: child escaped in a parent patch", label)
					}
				}
				if len(s.Items) != 3 || s.Items[0].Role != "user" || s.Items[1].ToolID != "parent" || s.Items[2].Role != "assistant" {
					t.Errorf("%s: expected user, parent tool, assistant; got %d rows", label, len(s.Items))
				}
				return s
			}
			check("live", parityText("Reviewing"))
			p.emit(
				`{"type":"tool_execution_end","toolCallId":"parent","toolName":"worker","result":{`+result+`}}`,
				`{"type":"message_end","message":{"role":"toolResult","toolCallId":"parent","toolName":"worker",`+result+`}}`,
				`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Reviewing complete"}]}}`,
				`{"type":"agent_settled"}`,
			)
			p.awaitOp("run", "completed")
			final := check("readback", func(s proto.Snapshot) bool { return p.historyReady(s, 1, 5, "live-1/0") })
			require.That(t, final.Items[1].Text == "Cards inspected" && final.Items[1].MessageIndex == 4 && final.Items[1].HasResult, final.Items)
			var page proto.SessionHistoryPage
			err := p.call(proto.MethodSessionHistory, proto.SessionHistoryParams{Session: p.h, Revision: final.Revision, Before: len(final.Items)}, &page)
			require.That(t, err == nil && page.ItemBase == 0 && page.Revision == final.Revision && len(page.Items) == 3 && reflect.DeepEqual(page.Items, final.Items), err, page)
			if index == 0 { // Only the direct route grants a Worker transcript here.
				ref := proto.WorkerTranscriptParams{Session: p.h, ToolID: "parent", Task: task(0), BindingEpoch: &final.Meta.BindingEpoch}
				child := callResult[proto.WorkerTranscript](p.w, proto.MethodSessionWorkerTranscript, ref)
				read, ok := toolItem(child.Items, "read")
				require.That(t, ok && child.ID == tDone && read.ToolID == "child-read-1" && read.Text == "WORKER_CHILD_TOOL_OUTPUT", child)
			}

			// Drop both subscriptions so open must rebuild from native history.
			p.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h}, nil)
			cold := func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold }
			check("closed", cold)
			for _, w := range []*wire{p.observer, p.w} {
				w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: p.h}, nil)
			}
			opened := callResult[proto.SessionOpened](p.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: final.Meta.LogicalID})
			require.That(t, opened.Session.Session != p.h, opened)
			p.watch(opened.Session.Session)
			reopened := check("reopened", cold)
			require.That(t, reopened.Items[1].Text == "Cards inspected" && reopened.Items[2].Text == "Reviewing complete" && reopened.Items[2].MessageIndex == 5, reopened.Items)
		})
	}
}
