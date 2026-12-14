package session

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/extensions/sessionview"
	"github.com/yaocccc/mogu/internal/require"
)

// The old provider's checkpoint and tool name are not session UI inputs.
// A tool result must still survive both ordinary history and live replay.
func TestPlanToolIsOrdinaryTranscriptData(t *testing.T) {
	const private = `{"type":"custom","id":"state","parentId":null,"customType":"sol-pi-online-context-state-v1","data":{"version":1,"plan":[{"id":"p","goal":"private","status":"pending"}]}}`
	const details = `{"plan":[{"id":"a","goal":"Inspect","status":"completed"}]}`
	const result = `{"role":"toolResult","toolName":"update_plan","toolCallId":"call","content":[{"type":"text","text":"updated"}],"details":` + details + `}`
	const history = `{"entries":[` + private + `,{"type":"message","id":"tool","parentId":"state","message":` + result + `}],"leafId":"tool"}`

	var native, live, restored, fallback State
	live.SetExtensionProjection(&sessionview.State{})
	restored.SetExtensionProjection(&sessionview.State{})
	fallback.SetExtensionProjection(&sessionview.State{})
	live.Apply(json.RawMessage(`{"type":"entry_appended","entry":` + private + `}`))
	require.That(t, len(live.Items) == 0 && live.MessageCount == 0, "private entry created a display item")
	live.Apply(json.RawMessage(`{"type":"tool_execution_end","toolName":"update_plan","toolCallId":"child","parentToolCallId":"parent","result":{"details":` + details + `}}`))
	require.That(t, len(live.Items) == 0, "nested tool result leaked into the parent transcript")
	live.Apply(json.RawMessage(`{"type":"message_end","message":` + result + `}`))
	require.NoError(t, fallback.LoadMessages(json.RawMessage(`{"messages":[`+result+`]}`)))
	require.NoError(t, restored.LoadEntries(json.RawMessage(history)))
	require.NoError(t, native.LoadEntries(json.RawMessage(history)))
	for _, s := range []*State{&live, &restored, &fallback} {
		if len(s.Items) != 1 || s.MessageCount != 1 || !reflect.DeepEqual(s.Items, native.Items) {
			t.Fatalf("optional projection changed native transcript: %+v", s.Items)
		}
		item := s.Items[0]
		if item.Role != "tool" || item.ToolName != "update_plan" || item.Text != "updated" || string(item.Details) != details {
			t.Fatalf("tool result lost: %+v", item)
		}
	}
}
