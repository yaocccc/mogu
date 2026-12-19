package pi

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

type usageProbe struct {
	name, id, details string
}

func (u *usageProbe) ApplyToolDetails(name, id string, details json.RawMessage) {
	u.name, u.id, u.details = name, id, string(details)
}

func (u *usageProbe) Totals() (float64, float64) { return 3, 4 }

func TestPiLiveToolUsage(t *testing.T) {
	var run runEvents
	var probe *usageProbe
	run.setToolUsageFactory(func() driver.ToolUsageObserver {
		probe = &usageProbe{}
		return probe
	})
	require.That(t, probe == nil, "opening a writer must not pin the declarations yet")
	translated(t, &run, `{"type":"agent_start"}`)
	translated(t, &run, `{"type":"tool_execution_end","toolName":"inspect","toolCallId":"outer","result":{"toolCallId":"inner","details":{"count":1}}}`)
	require.That(t, probe != nil && *probe == (usageProbe{"inspect", "inner", `{"count":1}`}), probe)
	// An unnamed result uses the effective call ID remembered at execution end.
	e := translated(t, &run, `{"type":"message_end","message":{"role":"toolResult","toolCallId":"inner","details":{"count":2},"content":[]}}`)
	require.That(t, *probe == (usageProbe{"inspect", "inner", `{"count":2}`}), probe)
	require.That(t, e.State.Working.Input == 3 && e.State.Working.Output == 4, e.State.Working)
}
