//go:build linux

package daemon_test

import (
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestWorkerSnapshotAuthority(t *testing.T) {
	t.Parallel()
	for i, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			checkWorkerSnapshotAuthority(t, i)
		})
	}
}

func checkWorkerSnapshotAuthority(t *testing.T, index int) {
	const firstID, secondID = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"
	const prior = `{"index":0,"transcript":{"version":1,"id":"` + firstID + `"}}`
	const added = `{"index":1,"transcript":{"version":1,"id":"` + secondID + `"}}`
	const receipt = `{"kind":"worker-ui","background":true,"originToolCallId":"parent","batchId":"batch","revision":1,"tasks":[` + prior + `,` + added + `]}`
	const update = `{"type":"tool_execution_update","toolName":"worker","toolCallId":"parent","partialResult":{"details":{"kind":"worker-ui","tasks":[` + prior + `]}}}`
	const end = `{"type":"tool_execution_end","toolName":"worker","toolCallId":"parent","result":{"details":` + receipt + `}}`
	const late = `{"type":"tool_execution_update","toolName":"worker","toolCallId":"parent","partialResult":{"details":` + receipt + `}}`
	cases := []struct{ name, partial, result string }{
		{"aborted", update, strings.Replace(end, `"result":`, `"aborted":true,"result":`, 1)},
		{"failed", update, strings.Replace(end, `"result":`, `"isError":true,"result":`, 1)},
		{"innerError", update, strings.Replace(end, `"result":{`, `"isError":false,"result":{"isError":true,`, 1)},
		{"wrongID", update, strings.Replace(end, `"details":`, `"toolCallId":"other","details":`, 1)},
		{"failedCard", strings.Replace(update, `"partialResult":`, `"isError":true,"partialResult":`, 1), end},
	}
	if index == 0 {
		cases = cases[:1]
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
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
				p.requirePayload(i.Details, receipt)
			}
			check(s)
			// A late partial must not reopen an already finished tool.
			p.emit(late, `{"type":"turn_start","turnIndex":1}`)
			check(p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool { return s.Meta.Working.Turn == 2 }))
			// Nor can the ignored partial lend its name to an unnamed result.
			p.emit(strings.Replace(end, `"toolName":"worker",`, "", 1), `{"type":"turn_start","turnIndex":2}`)
			check(p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool { return s.Meta.Working.Turn == 3 }))
			_, inputs := p.piCalls(t)
			require.That(t, len(inputs) == 1 && inputs[0] == "/controller-hold", inputs)
		})
	}
}
