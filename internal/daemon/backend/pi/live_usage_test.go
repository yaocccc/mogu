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

func TestPiLiveUnnamedToolUsage(t *testing.T) {
	var run runEvents
	var probe usageProbe
	run.setToolUsageFactory(func() driver.ToolUsageObserver { return &probe })
	translated(t, &run, `{"type":"agent_start"}`)
	const update = `{"type":"tool_execution_update","toolCallId":"call","partialResult":{"details":{"count":1}}}`
	_, ok := run.translate([]byte(update))
	require.That(t, !ok && probe == (usageProbe{}), probe)

	translated(t, &run, `{"type":"tool_execution_start","toolCallId":"call","toolName":"inspect","args":{}}`)
	const details = `{"background":true,"originToolCallId":"call","batchId":"b","revision":1}`
	const end = `"type":"tool_execution_end","toolCallId":"call","result":{"details":` + details + `}}`
	e := translated(t, &run, `{`+end)
	require.That(t, probe == (usageProbe{"inspect", "call", details}), probe)
	require.That(t, e.Kind == driver.StateUpdated && e.State.Working != nil && e.State.Snapshot == nil &&
		e.Live == nil && e.Display == nil && len(run.background) == 0, e)
	receipt := translated(t, &run, `{"toolName":"inspect",`+end)
	require.That(t, receipt.State.Snapshot != nil, receipt)
	_, ok = run.translate([]byte(update))
	require.That(t, !ok && probe.details == details, probe)
}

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
