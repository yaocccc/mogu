package session

import (
	"encoding/json"
	"github.com/yaocccc/mogu/internal/daemon/extensions/sessionview"
	"github.com/yaocccc/mogu/internal/require"
	"testing"
)

const pendingPlan = `[{"id":"a","goal":"Inspect","status":"pending"}]`
const donePlan = `[{"id":"a","goal":"Inspect","status":"completed"}]`

func planEntry(id, parent, plan string) string {
	return `{"id":"` + id + `","parentId":` + parent + `,"type":"custom","customType":"sol-pi-online-context-state-v1","data":{"version":1,"plan":` + plan + `}}`
}
func TestPlanLiveNestedAndHistory(t *testing.T) {
	var s State
	s.SetExtensionProjection(&sessionview.State{})
	old := planEntry("old", "null", pendingPlan)
	require.NoError(t, s.LoadEntries(json.RawMessage(`{"entries":[`+old+`],"leafId":"old"}`)))
	require.That(t, len(s.Plan) == 1 && s.Plan[0].Status == "pending", s.Plan)
	latest := planEntry("latest", `"old"`, donePlan)
	s.Apply(json.RawMessage(`{"type":"entry_appended","entry":` + latest + `}`))
	revision := s.PlanRevision
	// A nested update is visible without leaking a child into the transcript.
	s.Apply(json.RawMessage(`{"type":"tool_execution_end","toolName":"update_plan","toolCallId":"child","parentToolCallId":"parent","result":{"details":{"plan":` + donePlan + `}}}`))
	if len(s.Items) != 0 || s.Plan[0].Status != "completed" || s.PlanRevision != revision {
		t.Fatalf("nested: %#v", s)
	}
	// An in-flight old refresh must not roll back the live update.
	require.NoError(t, s.LoadEntries(json.RawMessage(`{"entries":[`+old+`],"leafId":"old"}`)))
	require.That(t, s.Plan[0].Status == "completed", "stale refresh replaced live plan")
	compact := `{"type":"compaction","id":"compact","parentId":"latest","summary":"summary"}`
	snapshot := json.RawMessage(`{"entries":[` + old + `,` + latest + `,` + compact + `],"leafId":"compact"}`)
	require.NoError(t, s.LoadEntries(snapshot))
	var restored State
	restored.SetExtensionProjection(&sessionview.State{})
	require.NoError(t, restored.LoadEntries(snapshot))
	require.That(t, len(restored.Plan) == 1 && restored.Plan[0].Status == "completed", "restore lost plan")
	// Explicit branch navigation clears a plan not present on the target branch.
	require.NoError(t, s.LoadEntries(json.RawMessage(`{"entries":[{"type":"message","id":"other","message":{"role":"user","content":"new branch"}}],"leafId":"other"}`)))
	require.That(t, len(s.Plan) == 0, "plan leaked across branches")
}

func TestPlanSessionResetAndMessageFallback(t *testing.T) {
	var s State
	s.SetExtensionProjection(&sessionview.State{})
	require.NoError(t, s.LoadState(json.RawMessage(`{"sessionId":"first"}`)))
	messages := json.RawMessage(`{"messages":[{"role":"toolResult","toolName":"update_plan","toolCallId":"a","details":{"plan":` + pendingPlan + `}},{"role":"toolResult","toolName":"update_plan","toolCallId":"b","details":{"plan":` + donePlan + `}}]}`)
	require.NoError(t, s.LoadMessages(messages))
	require.That(t, len(s.Plan) == 1 && s.Plan[0].Status == "completed", "fallback missing latest plan")
	revision := s.PlanRevision
	require.NoError(t, s.LoadMessages(messages))
	require.That(t, s.PlanRevision == revision, "repeated fallback changed revision")
	s.Apply(json.RawMessage(`{"type":"entry_appended","entry":` + planEntry("live", "null", pendingPlan) + `}`))
	require.NoError(t, s.LoadState(json.RawMessage(`{"sessionId":"second"}`)))
	require.That(t, len(s.Plan) == 0, "new session retained plan")
	require.NoError(t, s.LoadMessages(messages))
	require.That(t, len(s.Plan) == 1 && s.Plan[0].Status == "completed", "old reconciliation cursor blocked the new session fallback")
}
