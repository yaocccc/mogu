package pi

import (
	"fmt"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiLiveWindowRows(t *testing.T) {
	var r runEvents
	translated(t, &r, `{"type":"agent_start"}`)
	message := func(n int) string {
		return fmt.Sprintf(`{"type":"message_end","message":{"role":"assistant","content":"reply %d"}}`, n)
	}
	first := translated(t, &r, message(1))
	require.That(t, first.Live != nil && len(first.Live.Items) == 1 && first.Live.Items[0].ID != "", first.Live)
	id := first.Live.Items[0].ID
	for n := 2; n < 512; n++ {
		translated(t, &r, message(n))
	}
	full := translated(t, &r, message(512))
	roll := translated(t, &r, message(513))
	next := translated(t, &r, message(514))
	require.That(t, full.Live != nil && roll.Live != nil && next.Live != nil, "missing row boundary frame")
	require.That(t, full.Live.WindowStart == 1 && full.Live.MessageCount == 512 && len(full.Live.Items) == 512 && full.Live.Items[511].MessageIndex == 512, full.Live.MessageCount)
	require.That(t, len(roll.Live.Items) == 1 && roll.Live.Items[0].ID != id && roll.TurnID == first.TurnID, id, roll.Live)
	require.That(t, roll.Live.WindowStart == 513 && roll.Live.MessageCount == 513 && roll.Live.Items[0].MessageIndex == 513, roll.Live)
	require.That(t, next.Live.MessageCount == 514 && len(next.Live.Items) == 2, next.Live)
	a, b := next.Live.Items[0], next.Live.Items[1]
	require.That(t, a.ID == roll.Live.Items[0].ID && a.MessageIndex == 513 && b.MessageIndex == 514 && b.ID != full.Live.Items[1].ID, a, b)
	require.That(t, first.Live.MessageCount == 1 && first.Live.Items[0].ID == id && first.Live.Items[0].Text == "reply 1" && first.Live.Items[0].MessageIndex == 1, first.Live)
}

func TestPiLiveWindowCrossesLimitWithinFrame(t *testing.T) {
	var r runEvents
	translated(t, &r, `{"type":"agent_start"}`)
	translated(t, &r, `{"type":"message_end","message":{"role":"user","content":"first"}}`)
	// More than one block can arrive at once. A frame can cross the row
	// budget before admit rotates the private projection on the next event.
	for i := range 2 {
		translated(t, &r, fmt.Sprintf(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"line %d"},{"type":"text","text":"more"}]}}`, i))
	}
	content := strings.Repeat(`{"type":"text","text":"item"},`, maxLiveRows-4)
	e := translated(t, &r, `{"type":"message_end","message":{"role":"assistant","content":[`+content+`{"type":"text","text":"last"}]}}`)
	require.That(t, e.Live.WindowStart == 3 && e.Live.MessageCount == 4 && len(e.Live.Items) == maxLiveRows-1, e.Live.WindowStart, e.Live.MessageCount, len(e.Live.Items))
	require.That(t, e.Live.Items[0].Text == "line 1" && e.Live.Items[len(e.Live.Items)-1].Text == "last", "split a message across the row boundary")
}

func TestPiLiveWindowToolResultBeforeEarlierBlock(t *testing.T) {
	var r runEvents
	translated(t, &r, `{"type":"agent_start"}`)
	translated(t, &r, `{"type":"message_end","message":{"role":"user","content":"first"}}`)
	translated(t, &r, `{"type":"message_end","message":{"role":"assistant","content":[{"type":"toolCall","name":"read","id":"t"},{"type":"text","text":"next"}]}}`)
	result := translated(t, &r, `{"type":"message_end","message":{"role":"toolResult","toolCallId":"t","toolName":"read","content":"done"}}`)
	// A result updates the call in place but owns its native ordinal.
	require.That(t, len(result.Live.Items) == 3 && result.Live.Items[1].MessageIndex == 3 && result.Live.Items[2].MessageIndex == 2, result.Live.Items)
	content := strings.Repeat(`{"type":"text","text":"block"},`, maxLiveRows-2)
	e := translated(t, &r, `{"type":"message_end","message":{"role":"assistant","content":[`+content+`{"type":"text","text":"last"}]}}`)
	require.That(t, e.Live.WindowStart == 4 && len(e.Live.Items) == maxLiveRows-1, "omitted an earlier result", e.Live.WindowStart, len(e.Live.Items))
}

func TestPiLiveWindowBoundProgress(t *testing.T) {
	var r runEvents
	translated(t, &r, `{"type":"agent_start"}`)
	translated(t, &r, `{"type":"message_end","message":{"role":"user","content":"prompt"}}`)
	translated(t, &r, `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"checking"},{"type":"toolCall","id":"t","name":"bash"}],"usage":{"input":21,"output":7}}}`)
	start := translated(t, &r, `{"type":"tool_execution_start","toolCallId":"t","toolName":"bash","args":{"command":"build"}}`)
	padding := strings.Repeat("x", 50<<10)
	for i := 0; i < 164; i++ {
		output := fmt.Sprintf("%d:%s", i, padding)
		e := translated(t, &r, `{"type":"tool_execution_update","toolCallId":"t","toolName":"bash","partialResult":{"content":[{"type":"text","text":"`+output+`"}]}}`)
		require.That(t, e.Live.MessageCount == 2 && len(e.Live.Items) == 3, i, e.Live.MessageCount, len(e.Live.Items))
		user, reply, tool := e.Live.Items[0], e.Live.Items[1], e.Live.Items[2]
		require.That(t, user.ID == start.Live.Items[0].ID && user.MessageIndex == 1 && user.Text == "prompt", user)
		require.That(t, reply.ID == start.Live.Items[1].ID && reply.MessageIndex == 2 && reply.Text == "checking", reply)
		require.That(t, tool.ID == start.Live.Items[2].ID && tool.MessageIndex == 2 && tool.Running && tool.Text == output, i)
		require.That(t, r.live.bytes <= 2*maxLiveBytes && e.State.Working.Active && e.State.Working.Output == 7, r.live.bytes, e.State.Working)
	}
	end := translated(t, &r, `{"type":"tool_execution_end","toolCallId":"t","result":{"content":"done"}}`)
	require.That(t, len(end.Live.Items) == 3 && end.Live.Items[2].Text == "done" && !end.Live.Items[2].Running, len(end.Live.Items))
	require.That(t, start.Live.Items[2].Running && start.Live.Items[2].Text == "", "mutated start frame")
}

func TestPiLiveWindowOversizedEnd(t *testing.T) {
	const start = `{"type":"message_start","message":{"role":"assistant","content":[]}}`
	const next = `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"next"}}`
	large := strings.Repeat("x", maxLiveBytes)
	for _, tc := range []struct{ name, partial string }{{"delta_limit", large}, {"repeated_start", "partial"}} {
		t.Run(tc.name, func(t *testing.T) {
			var r runEvents
			translated(t, &r, `{"type":"agent_start"}`)
			translated(t, &r, start)
			first := translated(t, &r, `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"`+tc.partial+`"}}`)
			_, ok := r.translate([]byte(`{"type":"message_end","message":{"role":"assistant","content":"` + large + `","usage":{"input":11,"output":9}}}`))
			require.That(t, !ok, "oversized final was admitted")
			if tc.name == "repeated_start" {
				translated(t, &r, start)
			}
			e := translated(t, &r, next)
			require.That(t, e.Live.MessageCount == 2 && len(e.Live.Items) == 2, e.Live.MessageCount, len(e.Live.Items))
			a, b := e.Live.Items[0], e.Live.Items[1]
			require.That(t, !a.Running && a.Text == tc.partial && a.ID == first.Live.Items[0].ID && first.Live.Items[0].Running, "lost or mutated partial")
			require.That(t, b.ID != a.ID && b.MessageIndex == 2 && b.Running && b.Text == "next" && e.Text == "next", b.ID, b.MessageIndex)
			require.That(t, e.State.Working.Turn == 2 && e.State.Working.Input == 11 && e.State.Working.Output == 10, e.State.Working)
		})
	}
}

// Fill one native event to the per-event cap with retained private payload.
func fullLiveEvent(t *testing.T, r *runEvents, raw string) driver.Event {
	t.Helper()
	raw = strings.Replace(raw, "...", strings.Repeat("x", maxLiveBytes-len(raw)+3), 1)
	e, ok := r.translate([]byte(raw))
	require.That(t, ok && len(raw) == maxLiveBytes, "rejected full event", len(raw))
	return e
}

func TestPiLiveWindowBytes(t *testing.T) {
	var r runEvents
	translated(t, &r, `{"type":"agent_start"}`)
	first := fullLiveEvent(t, &r, `{"type":"message_end","message":{"role":"assistant","details":"...","content":[{"type":"text","text":"a"},{"type":"text","text":"b"}]}}`)
	require.That(t, first.Live != nil && first.Live.MessageCount == 1 && len(first.Live.Items) == 2, first.Live)
	full := fullLiveEvent(t, &r, `{"type":"tool_execution_start","toolCallId":"t","toolName":"worker","args":{"data":"..."}}`)
	require.That(t, r.live.bytes == 2*maxLiveBytes, r.live.bytes)
	require.That(t, full.Live != nil && full.Live.MessageCount == 1 && len(full.Live.Items) == 3, "missing frame at byte limit")
	// Replacing the arguments fits; adding independent details to them does not.
	replaced := fullLiveEvent(t, &r, `{"type":"tool_execution_update","toolCallId":"t","toolName":"worker","args":{"updated":"..."}}`)
	require.That(t, len(replaced.Live.Items) == 3 && replaced.Live.Items[0].ID == first.Live.Items[0].ID, len(replaced.Live.Items))
	progress := fullLiveEvent(t, &r, `{"type":"tool_execution_update","toolCallId":"t","toolName":"worker","partialResult":{"content":"progress","details":"..."}}`)
	require.That(t, progress.Live != nil && progress.Live.MessageCount == 1 && len(progress.Live.Items) == 1, "missing byte rollover")
	tool := progress.Live.Items[0]
	require.That(t, progress.ItemID == "t" && tool.Running && tool.ToolID == "t" && tool.ID == full.Live.Items[2].ID && tool.MessageIndex == 0, tool.ID, tool.MessageIndex)
	require.That(t, len(tool.Details) == 0 && tool.Text == "progress", "private details escaped or progress lost")
	next := fullLiveEvent(t, &r, `{"type":"message_end","message":{"role":"assistant","details":"...","content":[{"type":"text","text":"c"},{"type":"text","text":"d"}]}}`)
	require.That(t, next.Live != nil && next.Live.MessageCount == 2 && len(next.Live.Items) == 3, next.Live)
	for i, item := range next.Live.Items[:2] {
		require.That(t, item.MessageIndex == 2 && item.ID != first.Live.Items[i].ID, item)
	}
	require.That(t, next.Live.Items[2].MessageIndex == 0 && next.Live.Items[2].ID == tool.ID, next.Live)
	last := translated(t, &r, `{"type":"message_end","message":{"role":"assistant","content":"e","details":"`+strings.Repeat("y", 1024)+`"}}`)
	require.That(t, last.Live != nil && len(last.Live.Items) == 1, last.Live)
	item := last.Live.Items[0]
	require.That(t, last.Live.MessageCount == 3 && item.MessageIndex == 3 && item.ID != first.Live.Items[0].ID && item.ID != next.Live.Items[0].ID, last.Live)
}

func TestPiLiveWindowActive(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count int
		start bool
	}{
		{"rows", maxLiveRows, false},
		{"empty_start", maxLiveRows, true},
		{"bytes", 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r runEvents
			translated(t, &r, `{"type":"agent_start"}`)
			for i := 1; i < tc.count; i++ {
				translated(t, &r, fmt.Sprintf(`{"type":"message_end","message":{"role":"assistant","content":"m%d"}}`, i))
			}
			if tc.start {
				start := translated(t, &r, `{"type":"message_start","message":{"role":"assistant","content":[]}}`)
				require.That(t, start.Live.MessageCount == tc.count, start.Live.MessageCount)
			}
			if tc.name == "bytes" {
				r.live.bytes = 2*maxLiveBytes - 2
			}
			const end = `{"type":"message_end","message":{"role":"assistant","content":"abcd"}}`
			first := translated(t, &r, `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"ab"}}`)
			a := first.Live.Items[len(first.Live.Items)-1]
			require.That(t, first.Live.MessageCount == tc.count && a.MessageIndex == tc.count && a.Text == "ab" && a.Running, a)
			for _, raw := range []string{
				`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"cd"}}`,
				end, end,
			} {
				if tc.name == "bytes" && raw == end {
					// Force a byte check on the final snapshot and its replay.
					r.live.bytes = 2 * maxLiveBytes
				}
				e := translated(t, &r, raw)
				b := e.Live.Items[len(e.Live.Items)-1]
				require.That(t, e.Live.MessageCount == tc.count && b.MessageIndex == tc.count && b.ID == a.ID && b.Text == "abcd" && b.Running == (raw != end), b)
				require.That(t, r.live.bytes <= 2*maxLiveBytes && len(e.Live.Items) <= maxLiveRows, r.live.bytes)
			}
			next := translated(t, &r, `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"next"}}`)
			b := next.Live.Items[len(next.Live.Items)-1]
			require.That(t, next.Live.MessageCount == tc.count+1 && b.MessageIndex == tc.count+1 && b.ID != a.ID && b.Text == "next", b)
			require.That(t, first.Live.Items[len(first.Live.Items)-1].Text == "ab", a)
		})
	}
}

func TestPiLiveWindowToolTail(t *testing.T) {
	var r runEvents
	translated(t, &r, `{"type":"agent_start"}`)
	fullLiveEvent(t, &r, `{"type":"message_end","message":{"role":"user","content":"prompt","details":"..."}}`)
	first := fullLiveEvent(t, &r, `{"type":"message_start","message":{"role":"assistant","details":"...","content":[{"type":"toolCall","name":"read","id":"t"},{"type":"text","text":"a"}]}}`)
	r.live.deltas = maxLiveBytes - 1
	start := translated(t, &r, `{"type":"tool_execution_start","toolName":"read","toolCallId":"t","args":{"path":"`+strings.Repeat("p", 1024)+`"}}`)
	require.That(t, start.Live.MessageCount == 2 && len(start.Live.Items) == 2, len(start.Live.Items))
	r.live.bytes = 2 * maxLiveBytes
	const delta = `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":1,"delta":"b"}}`
	e := translated(t, &r, delta)
	require.That(t, e.Live.MessageCount == 2 && len(e.Live.Items) == 2, e.Live)
	tool, reply := e.Live.Items[0], e.Live.Items[1]
	require.That(t, tool.ID == first.Live.Items[1].ID && tool.MessageIndex == 2 && tool.Running, tool)
	require.That(t, reply.ID == first.Live.Items[2].ID && reply.MessageIndex == 2 && reply.Text == "ab", reply)
	require.That(t, r.live.bytes > maxLiveBytes && r.live.bytes <= 2*maxLiveBytes, r.live.bytes)
	_, ok := r.translate([]byte(delta))
	require.That(t, !ok, "window reset the cumulative delta limit")
}

func TestPiLiveRetryWorking(t *testing.T) {
	var r runEvents
	var runs int
	r.live.working.NewExtensions = func() driver.ToolUsageObserver {
		runs++
		return nil
	}
	start := translated(t, &r, `{"type":"agent_start"}`)
	failed := translated(t, &r, `{"type":"message_end","message":{"role":"assistant","stopReason":"error","content":"failed","usage":{"input":35,"output":7}}}`)
	before := *failed.State.Working
	require.That(t, before.Active && !before.Started.IsZero() && before.Started == start.State.Working.Started && before.Turn == 1 && before.Input == 35 && before.Output == 7, before)
	r.translate([]byte(`{"type":"agent_end"}`))
	r.translate([]byte(`{"type":"auto_retry_start"}`))
	translated(t, &r, `{"type":"agent_start"}`)
	next := translated(t, &r, `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"next"}}`)
	w := next.State.Working
	require.That(t, w.Active && w.Started == before.Started && w.Turn == 2 && w.Input == 35 && w.Output == 8, w)
	require.That(t, runs == 1 && next.TurnID != failed.TurnID, runs, failed.TurnID, next.TurnID)
	require.That(t, next.Live != nil && next.Live.MessageCount == 1 && len(next.Live.Items) == 1 && next.Live.Items[0].Text == "next", next.Live)
	end := translated(t, &r, `{"type":"agent_settled"}`)
	fresh := translated(t, &r, `{"type":"agent_start"}`).State.Working
	require.That(t, runs == 2 && fresh.Active && fresh.Turn == 0 && fresh.Input == 0 && fresh.Output == 0 && fresh.Ended.IsZero(), runs, fresh)
	require.That(t, !end.State.Working.Active && end.State.Working.Output == 8 && w.Active && *failed.State.Working == before, end.State.Working, failed.State.Working)
}
