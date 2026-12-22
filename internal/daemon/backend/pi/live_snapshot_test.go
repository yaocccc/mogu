package pi

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

type countedUsage struct {
	usageProbe
	calls int
}

func (u *countedUsage) ApplyToolDetails(name, id string, details json.RawMessage) {
	u.calls++
	u.usageProbe.ApplyToolDetails(name, id, details)
}

func TestPiLiveToolCompletion(t *testing.T) {
	const call = `"toolCallId":"call","toolName":"inspect"`
	const start = `{"type":"tool_execution_start",` + call + `}`
	const second = `{"type":"tool_execution_end",` + call + `,"result":{"content":"second","details":{"count":2}}}`
	for name, details := range map[string]string{
		"plain":  `{"count":1}`,
		"opaque": `{"background":true,"originToolCallId":"call","batchId":"b","revision":1}`,
	} {
		t.Run(name, func(t *testing.T) {
			var r runEvents
			var usage countedUsage
			r.live.working.NewExtensions = func() driver.ToolUsageObserver { return &usage }
			translated(t, &r, `{"type":"agent_start"}`)
			translated(t, &r, start)
			result := `"content":"first","details":` + details
			end := translated(t, &r, `{"type":"tool_execution_end",`+call+`,"result":{`+result+`}}`)
			require.That(t, end.Display != nil && string(end.Display.Details) == details && usage.calls == 1, end, usage)
			for _, raw := range []string{
				second,
				`{"type":"tool_execution_start","toolCallId":"call","toolName":3}`,
				second,
				`{"type":"tool_execution_update","toolCallId":"call","partialResult":{"details":{"count":3}}}`,
			} {
				late := translated(t, &r, raw)
				require.That(t, late.Display == nil && late.Live == nil && late.Report != nil && len(late.Report.Details) == 0, late)
			}
			next := translated(t, &r, `{"type":"message_end","message":{"role":"user","content":"next"}}`)
			require.That(t, next.Live != nil && len(next.Live.Items) == 2, next)
			tool := next.Live.Items[1]
			require.That(t, tool.ToolID == "call" && tool.Text == "first" && string(tool.Details) == details && usage.calls == 1, next.Live, usage)

			translated(t, &r, start)
			again := translated(t, &r, second)
			require.That(t, again.Display != nil && again.Display.Finished && again.Live != nil && len(again.Live.Items) == 2 &&
				again.Live.Items[1].Text == "second" &&
				usage.calls == 2 && usage.details == `{"count":2}`, again, usage)
		})
	}
}

func TestPiLiveToolResultReplay(t *testing.T) {
	for name, details := range map[string]string{
		"plain":  `{"count":1}`,
		"opaque": `{"background":true,"originToolCallId":"call","batchId":"b","revision":1}`,
	} {
		t.Run(name, func(t *testing.T) {
			var r runEvents
			var usage countedUsage
			r.live.working.NewExtensions = func() driver.ToolUsageObserver { return &usage }
			translated(t, &r, `{"type":"agent_start"}`)
			translated(t, &r, `{"type":"tool_execution_end","toolCallId":"call","toolName":"inspect","result":{"details":`+details+`}}`)
			const message = `{"type":"message_end","message":{"role":"toolResult","toolCallId":"call","details":`
			replay := translated(t, &r, message+details+`}}`)
			require.That(t, replay.Live.MessageCount == 1 && replay.Report == nil && usage.calls == 1, replay, usage)
			translated(t, &r, `{"type":"message_end","toolCallId":"call","message":{"role":"toolResult","details":`+details+`}}`)
			require.That(t, usage.calls == 1, "envelope ID charged twice", usage)
			const changed = `{"background":true,"originToolCallId":"call","batchId":"b","revision":2}`
			update := translated(t, &r, message+changed+`}}`)
			require.That(t, update.Report == nil && usage.calls == 2 && usage.usageProbe == (usageProbe{"inspect", "call", changed}), update, usage)
		})
	}
}

func TestPiLiveToolResultDifferentID(t *testing.T) {
	var r runEvents
	var usage countedUsage
	r.live.working.NewExtensions = func() driver.ToolUsageObserver { return &usage }
	translated(t, &r, `{"type":"agent_start"}`)
	end := translated(t, &r, `{"type":"tool_execution_end","toolName":"inspect","toolCallId":"outer","result":{"toolCallId":"inner","details":{"count":1}}}`)
	require.That(t, usage.id == "inner" && end.Report != nil && len(end.Report.Details) == 0, end, usage)
	translated(t, &r, `{"type":"message_end","message":{"role":"toolResult","toolCallId":"outer","details":{"count":1}}}`)
	require.That(t, usage.calls == 2 && usage.id == "outer", usage)
}

func TestPiLiveToolInvalidEnd(t *testing.T) {
	var r runEvents
	translated(t, &r, `{"type":"agent_start"}`)
	translated(t, &r, reportStart)
	bad := translated(t, &r, `{"type":"tool_execution_end",`+reportCall+`,"result":3}`)
	require.That(t, bad.Report != nil && bad.Report.End && bad.Live == nil, bad)
	end := translated(t, &r, reportEnd)
	require.That(t, end.Display != nil && end.Display.Finished && string(end.Display.Details) == `{"n":2}` &&
		end.Report != nil && len(end.Report.Details) == 0, end)
}
