package pi

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/pirpc"
	"github.com/yaocccc/mogu/internal/require"
)

// The actor and the native processor must share the same details. Nested
// events are not grants, and empty or malformed updates revoke a live grant.
func TestRecordingReportOwnership(t *testing.T) {
	const childID = "00000000-0000-4000-8000-000000000001"
	details := json.RawMessage(`{
		"rpc":"payload.transcript","jobs":[
			{"slot":7,"busy":true,"engine":"local","record":{"version":1,"id":"` + childID + `","method":"payload.transcript"}},
			{"slot":8,"record":{"version":1,"id":"../x"}}, {"slot":9}]}`)
	for _, event := range []struct{ kind, field string }{{"tool_execution_update", "partialResult"}, {"tool_execution_end", "result"}} {
		raw := `{"type":"` + event.kind + `","toolName":"ns.audit","toolCallId":"call","` + event.field + `":{"details":` + string(details) + `}}`
		e, record, ok := pirpc.DecodeActorEvent([]byte(raw))
		r := e.ToolReport
		require.That(t, ok && r != nil && record.Decoded != nil && &r.Details[0] == &record.Decoded.ToolDetails()[0])
		nested, ok := pirpc.DecodeEvent([]byte(`{"parentToolCallId":"p",` + raw[1:]))
		require.That(t, ok && nested.ToolReport == nil)
		require.That(t, r.ToolName == "ns.audit" && r.ToolID == "call" && r.End == (event.kind == "tool_execution_end") && string(r.Details) == string(details))
	}
	for _, partial := range []string{"{}", "3"} {
		e, _, ok := pirpc.DecodeActorEvent([]byte(`{"type":"tool_execution_update","toolCallId":"call","partialResult":` + partial + `}`))
		require.That(t, ok && e.ToolReport != nil && e.ToolReport.ToolName == "" && len(e.ToolReport.Details) == 0)
		require.That(t, e.ToolReport.ToolID == "call" && !e.ToolReport.End)
	}
}
