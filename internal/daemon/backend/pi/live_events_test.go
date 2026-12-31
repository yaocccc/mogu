package pi

import (
	"encoding/json"
	"strings"
	"testing"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func translated(t *testing.T, r *runEvents, raw string) driver.Event {
	t.Helper()
	e, ok := r.translate([]byte(raw))
	require.That(t, ok, raw)
	return e
}

func TestPiLiveBlocks(t *testing.T) {
	var r runEvents
	translated(t, &r, `{"type":"agent_start"}`)
	translated(t, &r, `{"type":"message_end","message":{"role":"user","content":"  First question  "}}`)
	first := translated(t, &r, `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"A"}}`)
	translated(t, &r, `{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","contentIndex":1,"delta":"private"}}`)
	translated(t, &r, `{"type":"message_update","assistantMessageEvent":{"type":"toolcall_start","contentIndex":2,"toolName":"write","id":"w"}}`)
	preview := translated(t, &r, `{"type":"message_update","assistantMessageEvent":{"type":"toolcall_delta","contentIndex":2,"delta":"{\"path\":\"file\",\"content\":\"begin"}}`)
	require.That(t, preview.Live != nil && preview.Live.Title == "  First question  " && preview.Live.MessageCount == 2 && len(preview.Live.Items) == 4, preview)
	items := preview.Live.Items
	require.That(t, items[1].Running && items[1].Text == "A" && items[2].Thinking == "private" && items[3].ToolID == "w" && items[3].MessageIndex == 2 && strings.Contains(string(items[3].Arguments), "begin") && !strings.Contains(preview.Text, "private"), items)
	final := translated(t, &r, `{"type":"message_end","message":{"role":"assistant","usage":{"input":5,"output":3},"content":[{"type":"text","text":"replacement"}]}}`)
	require.That(t, final.Live != nil && len(final.Live.Items) == 2 && final.Live.Items[1].Text == "replacement" && !final.Live.Items[1].Running && final.Text == "replacement" && final.Display.Finished && final.ItemID == first.ItemID && final.TurnID == first.TurnID, final)
	require.That(t, first.Live.Items[1].Text == "A" && first.Live.Items[1].Running && first.State.Working.Output == 1 && final.State.Working.Output == 3, first, final)
}

func TestPiPrimaryEcho(t *testing.T) {
	const user = `{"type":"message_end","message":{"role":"user","timestamp":123,"content":"same"}}`
	start := rpc.Event{Data: []byte(`{"type":"agent_start"}`), AfterPrompt: "primary"}
	var r runEvents
	_, _, err := r.translateFrame(start)
	require.NoError(t, err)
	preview := translated(t, &r, strings.Replace(user, "message_end", "message_start", 1))
	require.That(t, preview.Live.Items[0].OperationID == "primary" && preview.Live.UserEchoes["123"] == "", "provisional echo authorized history")
	final := translated(t, &r, user)
	require.That(t, final.Live.UserEchoes["123"] == "primary", final.Live.UserEchoes)
	for _, gap := range []string{"", `{"type":"queue_update","steering":[]}`, `{"type":"agent_start"}`} {
		var r runEvents
		_, _, err := r.translateFrame(start)
		require.NoError(t, err)
		if gap != "" {
			r.translate([]byte(gap))
		}
		v := translated(t, &r, user).Live.Items[0]
		if gap == "" {
			require.That(t, v.OperationID == "primary", v)
		} else {
			require.That(t, v.OperationID == "", gap, v)
		}
	}
}

func TestPiPrimaryEchoAfterSystemMessage(t *testing.T) {
	var r runEvents
	_, _, err := r.translateFrame(rpc.Event{Data: []byte(`{"type":"agent_start"}`), AfterPrompt: "first"})
	require.NoError(t, err)
	translated(t, &r, `{"type":"turn_start"}`)
	// Pi can declare the initial tool set before the first user message.
	for _, kind := range []string{"message_start", "message_end"} {
		_, shown := r.translate([]byte(`{"type":"` + kind + `","message":{"role":"system","content":"","toolsAdded":[{"name":"read"}]}}`))
		require.That(t, !shown, "system message appeared in the transcript")
	}
	const user = `{"type":"message_end","message":{"role":"user","timestamp":123,"content":"same"}}`
	preview := translated(t, &r, strings.Replace(user, "message_end", "message_start", 1))
	require.That(t, preview.Live.Items[0].OperationID == "first", preview.Live.Items)
	final := translated(t, &r, user)
	require.That(t, final.Live.UserEchoes["123"] == "first", final.Live.UserEchoes)
	translated(t, &r, `{"type":"message_end","message":{"role":"assistant","stopReason":"toolUse","content":[{"type":"toolCall","id":"t","name":"read","arguments":{}}]}}`)
	tool := translated(t, &r, `{"type":"tool_execution_start","toolCallId":"t","toolName":"read","args":{}}`)
	items := tool.Live.Items
	require.That(t, len(items) == 2 && items[0].Role == "user" && items[0].OperationID == "first" && items[1].Role == "tool" && items[1].Running, items)
	later := translated(t, &r, strings.Replace(user, "123", "124", 1)).Live.Items
	require.That(t, len(later) == 3 && later[2].Role == "user" && later[2].OperationID == "", later)
}

func TestPiSteerSlotEvidence(t *testing.T) {
	const (
		start = `{"type":"agent_start"}`
		one   = `{"type":"queue_update","steering":["private"]}`
		two   = `{"type":"queue_update","steering":["private","private"]}`
		empty = `{"type":"queue_update","steering":[]}`
		user  = `{"type":"message_start","userOperation":"fake","message":{"role":"user","content":"private"}}`
	)
	for _, tc := range []struct {
		name, afterACK, between string
	}{
		{"still queued", one, ""},
		{"two removed", two, empty},
		{"new run", start, empty},
		{"retry", `{"type":"auto_retry_start"}`, empty},
		{"malformed", `{"type":"queue_update","steering":null}`, empty},
		{"bad slot", `{"type":"queue_update","steering":[null]}`, empty},
		{"unrelated", empty, `{"type":"turn_start"}`},
		{"nested", empty, `{"type":"message_start","parentToolCallId":"child","message":{"role":"user","content":"private"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r runEvents
			translated(t, &r, start)
			r.translate([]byte(one))
			_, _, err := r.translateFrame(rpc.Event{QueuedOperation: "A", Data: []byte(tc.afterACK)})
			require.NoError(t, err)
			if tc.between != "" {
				r.translate([]byte(tc.between))
			}
			e := translated(t, &r, user)
			require.That(t, e.Live.Items[0].OperationID == "", e.Live.Items)
		})
	}
	// Anonymous slots keep their position without taking a later steer ID.
	var r runEvents
	translated(t, &r, start)
	r.translate([]byte(one))
	r.translate([]byte(two))
	_, _, err := r.translateFrame(rpc.Event{QueuedOperation: "B", Data: []byte(one)})
	require.NoError(t, err)
	first := translated(t, &r, user)
	r.translate([]byte(empty))
	second := translated(t, &r, user)
	require.That(t, first.Live.Items[0].OperationID == "" && len(second.Live.Items) == 2 && second.Live.Items[1].OperationID == "B", second.Live.Items)

	// Follow-up queue counts survive settlement for conservative post-abort clearing,
	// while malformed followUp fields fail closed by clearing slot attribution.
	var rf runEvents
	translated(t, &rf, start)
	rf.translate([]byte(`{"type":"queue_update","steering":["s"],"followUp":["f"]}`))
	_, _, err = rf.translateFrame(rpc.Event{QueuedOperation: "S1", Data: []byte(`{"type":"agent_settled"}`)})
	require.NoError(t, err)
	require.That(t, len(rf.live.steers.slots) == 1 && rf.live.steers.slots[0] == "S1" && rf.live.steers.followUp == 1, rf.live.steers)

	var rb runEvents
	translated(t, &rb, start)
	rb.translate([]byte(`{"type":"queue_update","steering":["s"],"followUp":null}`))
	require.That(t, len(rb.live.steers.slots) == 0 && rb.live.steers.followUp == 0, rb.live.steers)
}

func TestPiLiveParent(t *testing.T) {
	var r runEvents
	translated(t, &r, `{"type":"agent_start"}`)
	const child = `{"type":"tool_execution_end","toolCallId":"c","toolName":"read","parentToolCallId":"p","result":{"content":[{"type":"text","text":"child-only"}]}}`
	_, ok := r.translate([]byte(child))
	require.That(t, !ok, "unknown parent accepted")
	translated(t, &r, `{"type":"tool_execution_start","toolCallId":"p","toolName":"worker","args":{"tasks":[]}}`)
	progress := translated(t, &r, `{"type":"tool_execution_update","toolCallId":"p","toolName":"worker","partialResult":{"content":[{"type":"text","text":"working"}],"details":{"status":"running"}}}`)
	e := translated(t, &r, child)
	body, err := json.Marshal(e)
	require.NoError(t, err)
	require.That(t, e.Live != nil && e.Live.ParentToolID == "p" && e.ItemID == "c" && len(e.Live.Items) == 1 && !strings.Contains(string(body), "child-only"), e)
	end := translated(t, &r, `{"type":"tool_execution_end","toolCallId":"p","toolName":"worker","result":{"content":[{"type":"text","text":"done"}],"details":{"status":"completed"}}}`)
	p, q := progress.Live.Items[0], end.Live.Items[0]
	require.That(t, p.Running && p.Text == "working" && string(p.Details) == `{"status":"running"}` && !q.Running && q.HasResult && q.Text == "done" && string(q.Details) == `{"status":"completed"}`, p, q)
	_, ok = r.translate([]byte(`{"type":"message_end","message":{"role":"toolResult","parentToolCallId":"unknown","toolCallId":"c","content":"child-only"}}`))
	require.That(t, !ok, "nested result leaked as a top-level row")
	translated(t, &r, `{"type":"agent_start"}`)
	_, ok = r.translate([]byte(child))
	require.That(t, !ok, "old parent retained")
}

func TestPiLiveFailure(t *testing.T) {
	var r runEvents
	translated(t, &r, `{"type":"agent_start"}`)
	for _, raw := range []string{
		`{"type":"message_update","assistantMessageEvent":{"type":"error","error":{"role":"assistant","stopReason":"error","content":"partial","errorMessage":"secret"}}}`,
		`{"type":"message_end","message":{"role":"assistant","stopReason":"error","content":"partial","errorMessage":"secret"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"next"}}`,
	} {
		e := translated(t, &r, raw)
		body, err := json.Marshal(e)
		require.NoError(t, err)
		require.That(t, !strings.Contains(string(body), "secret") && e.Live != nil && len(e.Live.Items) > 0 && e.Live.Items[0].Error && e.Live.Items[0].Text == "partial" && e.State.Failed, e)
	}
	end := translated(t, &r, `{"type":"agent_settled"}`)
	require.That(t, end.Outcome == driver.TurnFailed && end.Live == nil && end.Display == nil && end.State.Failed && !end.State.Working.Active, end)
	_, ok := r.translate([]byte(`{"type":"message_end","message":{"role":"assistant","content":"late"}}`))
	require.That(t, !ok, "inactive message accepted")
}

func TestPiLiveLimits(t *testing.T) {
	var r runEvents
	translated(t, &r, `{"type":"agent_start"}`)
	_, ok := r.translate([]byte(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":100000,"delta":"X"}}`))
	require.That(t, !ok, "unbounded sparse block")
	_, ok = r.translate([]byte(`{"type":"message_update","message":null,"assistantMessageEvent":{"type":"text_delta","contentIndex":100000,"delta":"X"}}`))
	require.That(t, !ok, "null snapshot bypassed block limit")
	_, ok = r.translate([]byte(`{"type":"queue_update","steering":["` + strings.Repeat("x", 4<<20) + `"]}`))
	require.That(t, !ok, "oversized queue data retained")
	large := strings.Repeat("x", (64<<10)+1)
	e := translated(t, &r, `{"type":"tool_execution_end","toolCallId":"t","toolName":"worker","result":{"details":{"value":"`+large+`"}}}`)
	require.That(t, e.Live != nil && len(e.Live.Items) == 1 && len(e.Live.Items[0].Details) == 0 && len(e.Display.Details) == 0, "oversized details forwarded")
}

func TestPiLiveStartupBudget(t *testing.T) {
	var r runEvents
	for _, raw := range []string{
		`{"type":"agent_start"}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","delta":"` + strings.Repeat("x", 384<<10) + `"}}`,
	} {
		_, ok, err := r.translateFrame(rpc.Event{Data: []byte(raw)})
		require.That(t, ok && err == nil, err)
	}
	// Raw events alone fit, but a second cumulative frame would exceed 1 MiB.
	_, ok, err := r.translateFrame(rpc.Event{Data: []byte(`{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","delta":"."}}`)})
	require.That(t, !ok && err != nil, "startup retained unbudgeted live frames")
}

func TestPiLiveState(t *testing.T) {
	var r runEvents
	start := translated(t, &r, `{"type":"agent_start","turnId":"native"}`)
	require.That(t, start.Kind == driver.TurnStarted && start.TurnID == "native" && start.Display == nil && start.Live == nil && start.State != nil && start.State.Working.Active, start)
	turn := translated(t, &r, `{"type":"turn_start","turnIndex":2}`)
	require.That(t, turn.Kind == driver.StateUpdated && turn.State.Working.Turn == 3, turn)
	for _, raw := range []string{`{"type":"queue_update","steering":["now"],"followUp":["next"]}`, `{"type":"queue_update","steering":[]}`} {
		e, projected := r.translate([]byte(raw))
		require.That(t, !projected && e.State == nil, "native input must stay private", e)
	}
	on := translated(t, &r, `{"type":"compaction_start"}`)
	off := translated(t, &r, `{"type":"compaction_end"}`)
	require.That(t, *on.State.Compacting && !*off.State.Compacting, on, off)
	name := translated(t, &r, `{"type":"session_info_changed","name":""}`)
	level := translated(t, &r, `{"type":"thinking_level_changed","level":""}`)
	require.That(t, name.Kind == driver.NameUpdated && name.Text == "" && *level.State.Thinking == "", name, level)
	_, ok := r.translate([]byte(`{"type":"thinking_level_changed"}`))
	require.That(t, !ok, "missing level cleared selection")
	end := translated(t, &r, `{"type":"agent_settled","turnId":"native"}`)
	require.That(t, end.Kind == driver.TurnEnded && end.TurnID == "native" && !end.State.Working.Active && !end.State.Working.Ended.IsZero() && start.State.Working.Active, end)
	idle := translated(t, &r, `{"type":"thinking_level_changed","level":"low"}`)
	require.That(t, *idle.State.Working == *end.State.Working, "idle update erased final usage")
	next := translated(t, &r, `{"type":"agent_start"}`)
	require.That(t, next.State.Working.Active && next.State.Working.Turn == 0, "new run inherited previous usage")
}
