package session

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

// A private checkpoint and tool name are not session UI inputs.
// A tool result must still survive both ordinary history and live replay.
func TestPlanToolIsOrdinaryTranscriptData(t *testing.T) {
	const private = `{"type":"custom","id":"state","parentId":null,"customType":"example.state","data":{"version":1,"plan":[{"id":"p","goal":"private","status":"pending"}]}}`
	const details = `{"plan":[{"id":"a","goal":"Inspect","status":"completed"}]}`
	const result = `{"role":"toolResult","toolName":"update_plan","toolCallId":"call","content":[{"type":"text","text":"updated"}],"details":` + details + `}`
	const history = `{"entries":[` + private + `,{"type":"message","id":"tool","parentId":"state","message":` + result + `}],"leafId":"tool"}`

	var live, restored State
	live.Apply(json.RawMessage(`{"type":"entry_appended","entry":` + private + `}`))
	require.That(t, len(live.Items) == 0 && live.MessageCount == 0, "private entry created a display item")
	live.Apply(json.RawMessage(`{"type":"tool_execution_end","toolName":"update_plan","toolCallId":"child","parentToolCallId":"parent","result":{"details":` + details + `}}`))
	require.That(t, len(live.Items) == 0, "nested tool result leaked into the parent transcript")
	live.Apply(json.RawMessage(`{"type":"message_end","message":` + result + `}`))
	require.NoError(t, restored.LoadEntries(json.RawMessage(history)))
	require.That(t, live.MessageCount == 1 && restored.MessageCount == 1, live.MessageCount, restored.MessageCount)
	require.Thatf(t, len(live.Items) == 1 && reflect.DeepEqual(live.Items, restored.Items), "live: %+v, restored: %+v", live.Items, restored.Items)
	item := live.Items[0]
	require.Thatf(t, item.Role == "tool" && item.ToolName == "update_plan" && item.Text == "updated" && string(item.Details) == details, "tool result lost: %+v", item)
}
