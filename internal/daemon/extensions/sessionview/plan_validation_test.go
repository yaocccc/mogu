package sessionview

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestPlanResultValidationAndReplacement(t *testing.T) {
	var s State
	const pendingPlan = `[{"id":"a","goal":"Inspect","status":"pending"}]`
	const donePlan = `[{"id":"a","goal":"Inspect","status":"completed"}]`
	s.ObserveEvent(json.RawMessage(`{"type":"tool_execution_end","toolName":"update_plan","toolCallId":"one","result":{"details":{"plan":` + pendingPlan + `}}}`))
	require.That(t, len(s.Plan) == 1, "missing direct plan")
	for _, event := range []string{
		`{"type":"tool_execution_end","toolName":"update_plan","isError":true,"result":{"details":{"plan":` + donePlan + `}}}`,
		`{"type":"tool_execution_end","toolName":"update_plan","result":{"isError":true,"details":{"plan":` + donePlan + `}}}`,
		`{"type":"tool_execution_update","toolName":"update_plan","partialResult":{"details":{"plan":` + donePlan + `}}}`,
		`{"type":"tool_execution_end","toolName":"other","result":{"details":{"plan":` + donePlan + `}}}`,
		`{"type":"entry_appended","entry":{"type":"custom","customType":"sol-pi-online-context-state-v1","data":{"version":1,"plan":[{"id":"b","goal":"bad","status":"unknown"}]}}}`,
	} {
		s.ObserveEvent(json.RawMessage(event))
		require.That(t, s.Plan[0].Status == "pending", "invalid event changed plan", event)
	}
	s.ObserveMessage(Message{Role: "toolResult", ToolName: "update_plan", ToolCallID: "two", Details: json.RawMessage(`{"plan":[{"id":"new","goal":"New task","status":"in_progress"}]}`)}, true)
	require.That(t, len(s.Plan) == 1 && s.Plan[0].ID == "new", "plan was not replaced")
	s.ObserveEvent(json.RawMessage(`{"type":"entry_appended","entry":{"type":"custom","id":"empty","customType":"sol-pi-online-context-state-v1","data":{"version":1,"plan":[]}}}`))
	require.That(t, len(s.Plan) == 0, "empty authoritative plan did not clear")
}
