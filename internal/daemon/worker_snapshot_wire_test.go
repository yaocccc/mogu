//go:build linux

package daemon_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/extensions/protocol"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestWorkerSnapshotAuthority(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			checkWorkerSnapshotAuthority(t, i)
		})
	}
}

func checkWorkerSnapshotAuthority(t *testing.T, index int) {
	const prior = `{"index":0,"transcript":{"version":1,"id":"` + tLive + `"}}`
	const added = `{"index":1,"transcript":{"version":1,"id":"` + tDone + `"}}`
	const receipt = `{"kind":"worker-ui","background":true,"originToolCallId":"parent","batchId":"batch","revision":1,"tasks":[` + prior + `,` + added + `]}`
	const update = `{"type":"tool_execution_update","toolName":"worker","toolCallId":"parent","partialResult":{"details":{"kind":"worker-ui","tasks":[` + prior + `]}}}`
	const end = `{"type":"tool_execution_end","toolName":"worker","toolCallId":"parent","result":{"details":` + receipt + `}}`
	const late = `{"type":"tool_execution_update","toolName":"worker","toolCallId":"parent","partialResult":{"details":` + receipt + `}}`
	body := `{"name":"tool.snapshot","data":{"toolName":"worker","toolCallId":"parent","details":` + strings.Replace(receipt, `"revision":1`, `"revision":2`, 1) + `}}`
	notice, err := json.Marshal(map[string]string{"type": "extension_ui_request", "method": "notify", "message": protocol.EventPrefix + body})
	require.NoError(t, err)
	for _, tc := range []struct{ name, partial, result string }{
		{"aborted", update, strings.Replace(end, `"result":`, `"aborted":true,"result":`, 1)},
		{"failed", update, strings.Replace(end, `"result":`, `"isError":true,"result":`, 1)},
		{"innerError", update, strings.Replace(end, `"result":{`, `"isError":false,"result":{"isError":true,`, 1)},
		{"wrongID", update, strings.Replace(end, `"details":`, `"toolCallId":"other","details":`, 1)},
		{"failedCard", strings.Replace(update, `"partialResult":`, `"isError":true,"partialResult":`, 1), end},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := piScenarioFixture(t, "Workers", index)
			p.hold()
			p.emit(tc.partial, tc.result)
			s := p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool {
				i, ok := toolItem(s.Items, "worker")
				return ok && i.HasResult && !i.Running
			})
			check := func(s proto.Snapshot) {
				t.Helper()
				i, ok := toolItem(s.Items, "worker")
				require.That(t, ok && i.ToolID == "parent" && i.HasResult && !i.Running, i)
				// Neither the prior live descriptor nor the one first reported at
				// the invalid end may reach the recording bridge.
				for task, id := range []string{tLive, tDone} {
					ref := proto.WorkerTranscriptParams{Session: p.h, ToolID: i.ToolID, Task: &task, BindingEpoch: &s.Meta.BindingEpoch}
					if _, e := p.w.transcript(ref); e == nil || e.Code != proto.CodeNotFound {
						t.Errorf("task %d: want not found, got %v", task, e)
					}
					byID := proto.WorkerTranscriptParams{Session: p.h, ID: id, BindingEpoch: &s.Meta.BindingEpoch}
					if _, e := p.w.transcript(byID); e == nil || e.Code != proto.CodeNotFound {
						t.Errorf("ID %s: want not found, got %v", id, e)
					}
				}
				if n := transcriptReads(t, p.root, ""); n != 0 {
					t.Errorf("%d unauthorized bridge reads", n)
				}
				p.requirePayload(i.Details, receipt)
			}
			check(s)
			// Check the ignored partial on its own, before any snapshot could revoke access.
			p.emit(late, `{"type":"turn_start","turnIndex":1}`)
			check(p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool { return s.Meta.Working.Turn == 2 }))
			p.emit(string(notice), `{"type":"turn_start","turnIndex":2}`)
			check(p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool { return s.Meta.Working.Turn == 3 }))
			// Nor can the ignored partial lend its name to an unnamed result.
			p.emit(strings.Replace(end, `"toolName":"worker",`, "", 1), `{"type":"turn_start","turnIndex":3}`)
			check(p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool { return s.Meta.Working.Turn == 4 }))
		})
	}
}
