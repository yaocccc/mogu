package daemon

import (
	"cmp"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/require"
)

func usageTemplate(t *testing.T, name string) *toolview.Template {
	t.Helper()
	raw := fmt.Sprintf(`{"driver":["pi"],"tool":%q,
		"each":"details.jobs","index":".id","batch":"details.group",
		"live":{"input":".context","output":".produced","turns":".round"}}`, name)
	tpl, err := toolview.CompileUsage("accounting", []byte(raw))
	require.NoError(t, err)
	return tpl
}

// Only native replay fixtures use raw messages. Drivers supply named details.
func (u *toolUsage) Apply(raw json.RawMessage, callID string) {
	var m struct {
		ToolName, ToolCallID string
		Details              json.RawMessage
	}
	if json.Unmarshal(raw, &m) == nil {
		u.ApplyToolDetails(m.ToolName, cmp.Or(m.ToolCallID, callID), m.Details)
	}
}

func TestToolUsageLiveActorAndReplay(t *testing.T) {
	apply := checkToolUsageActorAndReplay(t)
	apply(`{"type":"agent_start"}`, 0, 0)
	const update = `{"type":"tool_execution_update","toolName":"run","toolCallId":"first","partialResult":{"details":{"group":"g","jobs":[`
	apply(update+`{"id":1,"context":100,"produced":5,"round":1}]}}}`, 100, 5)
	apply(update+`{"id":1,"context":40,"produced":7,"round":2}]}}}`, 40, 7)
	apply(update+`{"id":1,"context":100,"produced":999,"round":1}]}}}`, 40, 7)
	apply(`{"type":"tool_execution_end","toolName":"run","toolCallId":"continue","result":{"details":{"group":"g","jobs":[{"id":1,"context":40,"produced":3,"round":2}]}}}`, 40, 7)
	apply(`{"type":"message_end","message":{"role":"toolResult","toolName":"run","toolCallId":"continue","details":{"group":"g","jobs":[{"id":1,"produced":11,"round":3}]}}}`, 0, 11)
	// Same batch and index in a different tool do not collide. Without a
	// batch, the inner call ID must agree with the later toolResult.
	apply(`{"type":"tool_execution_end","toolName":"other","toolCallId":"outer","result":{"toolCallId":"g","details":{"jobs":[{"id":1,"produced":8,"context":9}]}}}`, 9, 19)
	apply(`{"type":"message_end","message":{"role":"toolResult","toolName":"other","toolCallId":"g","details":{"jobs":[{"id":1,"produced":8,"context":9}]}}}`, 9, 19)
	apply(`{"type":"agent_settled"}`, 9, 19)
	apply(`{"type":"agent_start"}`, 0, 0)
}

func TestToolUsageOmittedNames(t *testing.T) {
	apply := checkToolUsageActorAndReplay(t)
	// The resolved name selects the declaration; a familiar payload is not enough.
	const details = `"details":{"kind":"worker-ui","tasks":[{"index":1,"usage":{"lastInput":70,"output":90}}],"jobs":[{"id":1,"context":7,"produced":9}]}`
	apply(`{"type":"agent_start"}`, 0, 0)
	apply(`{"type":"tool_execution_start","toolCallId":"a","toolName":"run"}`, 0, 0)
	apply(`{"type":"tool_execution_update","toolCallId":"a","partialResult":{`+details+`}}`, 7, 9)
	apply(`{"type":"tool_execution_end","toolCallId":"a","result":{`+details+`}}`, 7, 9)
	apply(`{"type":"message_end","message":{"role":"toolResult","toolCallId":"a",`+details+`}}`, 7, 9)
	// A named update can be the first observation, even without details.
	apply(`{"type":"tool_execution_update","toolCallId":"b","toolName":"other","partialResult":{}}`, 7, 9)
	apply(`{"type":"tool_execution_end","toolCallId":"b","result":{"toolCallId":"inner",`+details+`}}`, 14, 18)
	apply(`{"type":"message_end","message":{"role":"toolResult","toolCallId":"inner",`+details+`}}`, 14, 18)
	apply(`{"type":"message_end","message":{"role":"toolResult","toolCallId":"c","toolName":"run",`+details+`}}`, 21, 27)
	apply(`{"type":"tool_execution_end","toolCallId":"c","result":{`+details+`}}`, 21, 27)
	apply(`{"type":"message_start","message":{"role":"toolResult","toolCallId":"d","toolName":"run"}}`, 21, 27)
	apply(`{"type":"message_end","message":{"role":"toolResult","toolCallId":"d",`+details+`}}`, 28, 36)
	apply(`{"type":"agent_settled"}`, 28, 36)
	apply(`{"type":"agent_start"}`, 0, 0)
	apply(`{"type":"tool_execution_end","toolCallId":"a","result":{`+details+`}}`, 0, 0)
}

func TestToolUsageFiniteTotals(t *testing.T) {
	apply := checkToolUsageActorAndReplay(t)
	apply(`{"type":"agent_start"}`, 0, 0)
	apply(`{"type":"tool_execution_end","toolCallId":"a","toolName":"run","result":{"details":{"jobs":[{"id":1,"context":1e308,"produced":1e308},{"id":2,"context":1e308,"produced":1e308},{"id":3,"context":7,"produced":9}]}}}`, 7, 9)
	apply(`{"type":"tool_execution_end","toolCallId":"b","toolName":"worker","result":{"details":{"kind":"worker-ui","tasks":[{"index":1,"usage":{"lastInput":1e308,"output":1e308}},{"index":2,"usage":{"lastInput":1e308,"output":1e308}}]}}}`, 7, 9)
}

func TestToolUsageFactoryPinsNativeKindAtRunStart(t *testing.T) {
	var b pluginBridge
	start := b.newToolUsage("pi")
	alt, err := toolview.CompileUsage("accounting", []byte(`{"driver":["codex"],"tool":"run",
		"each":"details.jobs","index":".id",
		"live":{"input":".otherInput","output":".otherOutput","turns":".round"}}`))
	require.NoError(t, err)
	b.views.Store(toolview.New(usageTemplate(t, "run"), alt))
	run := start()
	other := b.newToolUsage("codex")()
	missing := b.newToolUsage("")()
	b.views.Store(toolview.New())
	details := json.RawMessage(`{"jobs":[{"id":1,"context":7,"produced":9,"otherInput":4,"otherOutput":8,"round":1}]}`)
	run.ApplyToolDetails("run", "call", details)
	in, out := run.Totals()
	require.That(t, in == 7 && out == 9, "run did not pin the registry at start")
	other.ApplyToolDetails("run", "call", details)
	in, out = other.Totals()
	require.That(t, in == 4 && out == 8, "different native owner used the wrong declaration")
	for _, observer := range []driver.ToolUsageObserver{missing, start()} {
		observer.ApplyToolDetails("run", "call", details)
		in, out := observer.Totals()
		require.That(t, in == 0 && out == 0, "usage leaked across owners or registry generations")
	}
}

func TestToolUsageRequiresDeclaration(t *testing.T) {
	const details = `{"kind":"worker-ui","tasks":[{"index":0,"status":"completed","usage":{"turns":1,"output":7,"lastInput":2}}]}`
	viewOnly, err := toolview.Compile("custom", []byte(`{"driver":["pi"],"tool":"worker","card":{"title":"Custom"}}`))
	require.NoError(t, err)
	for _, views := range []*toolview.Registry{nil, (&Server{}).plugins.toolViews(), toolview.New(usageTemplate(t, "run")), toolview.New(viewOnly)} {
		observer := newToolUsage(views, "pi")
		observer.Apply(json.RawMessage(`{"role":"toolResult","toolName":"worker","toolCallId":"call","details":`+details+`}`), "")
		in, out := observer.Totals()
		live := views.Usage("pi", "worker", "call", json.RawMessage(details))
		require.That(t, in == 0 && out == 0 && len(live) == 0, "undeclared usage was counted")
	}
}
