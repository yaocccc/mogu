package pi

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/protocol"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiLiveSnapshotCapacity(t *testing.T) {
	var r runEvents
	receipt := func(id string) string {
		return `{"type":"tool_execution_end","toolCallId":"` + id + `","toolName":"inspect","result":{"details":{"background":true,"originToolCallId":"` + id + `","batchId":"b","revision":1}}}`
	}
	update := func(id, revision, finished string) bool {
		_, ok := r.toolSnapshot(&pirpc.ToolSnapshot{ToolCallID: id, ToolName: "inspect", Details: json.RawMessage(
			`{"background":true,"originToolCallId":"` + id + `","batchId":"b","revision":` + revision + `,"finishedAt":` + finished + `}`)})
		return ok
	}
	translated(t, &r, `{"type":"agent_start"}`)
	translated(t, &r, receipt("active"))
	require.That(t, update("active", "2", "0"))
	translated(t, &r, `{"type":"agent_settled"}`)
	for i := range maxLiveRows + 2 {
		id := strconv.Itoa(i)
		translated(t, &r, `{"type":"agent_start"}`)
		e := translated(t, &r, receipt(id))
		require.That(t, e.State.Snapshot != nil, "missing registration", id)
		require.That(t, update(id, "2", "1"), "missing final", id)
		require.That(t, len(r.background) <= maxLiveRows)
		translated(t, &r, `{"type":"agent_settled"}`)
	}
	translated(t, &r, `{"type":"agent_start"}`)
	_, replay := r.translate([]byte(receipt("active")))
	require.That(t, !replay && !update("active", "2", "1"))
	require.That(t, update("active", "3", "1"))
}

func TestPiLiveSnapshotScope(t *testing.T) {
	const base = `"background":true,"originToolCallId":"call","batchId":"b"`
	const end = `{"type":"tool_execution_end","toolCallId":"call","toolName":"inspect","result":{"details":{` + base + `,"revision":1}}}`
	const update = `{"name":"tool.snapshot","data":{"toolCallId":"call","toolName":"inspect","details":{` + base + `,"revision":2}}}`
	notify := func(r *runEvents, body string) bool {
		raw, err := json.Marshal(map[string]string{"type": "extension_ui_request", "method": "notify", "message": protocol.EventPrefix + body})
		require.NoError(t, err)
		_, ok := r.translate(raw)
		return ok
	}
	for name, raw := range map[string]string{
		"nested":   strings.Replace(end, `"result":`, `"parentToolCallId":"parent","result":`, 1),
		"aborted":  strings.Replace(end, `"result":`, `"aborted":true,"result":`, 1),
		"failed":   strings.Replace(end, `"result":`, `"isError":true,"result":`, 1),
		"error":    strings.Replace(end, `"details":`, `"isError":true,"details":`, 1),
		"wrongID":  strings.Replace(end, `"details":`, `"toolCallId":"inner","details":`, 1),
		"finished": strings.Replace(end, `"revision":`, `"finishedAt":1,"revision":`, 1),
		"history":  `{"type":"message_end","message":{"role":"toolResult","toolCallId":"call","toolName":"inspect","content":[],"details":{` + base + `}}}`,
	} {
		var r runEvents
		translated(t, &r, `{"type":"agent_start"}`)
		translated(t, &r, `{"type":"tool_execution_start","toolCallId":"parent","toolName":"inspect"}`)
		translated(t, &r, raw)
		require.That(t, !notify(&r, update), name)
	}
	var r runEvents
	translated(t, &r, `{"type":"agent_start"}`)
	translated(t, &r, end)
	for _, invalid := range []string{
		strings.Replace(update, `"inspect"`, `"other"`, 1),
		strings.Replace(update, `"call"`, `"other"`, 1),
		strings.Replace(update, `"originToolCallId":"call"`, `"originToolCallId":"other"`, 1),
		strings.Replace(update, `"revision":`, `"pad":"`+strings.Repeat("x", pirpc.MaxToolDetails)+`","revision":`, 1),
	} {
		require.That(t, !notify(&r, invalid))
	}
	require.That(t, notify(&r, update), "invalid notifications advanced the version")
}
