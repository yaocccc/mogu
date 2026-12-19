package pi

import (
	"fmt"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/session"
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
	require.That(t, full.Live.MessageCount == 512 && len(full.Live.Items) == 512 && full.Live.Items[511].MessageIndex == 512, full.Live.MessageCount)
	require.That(t, len(roll.Live.Items) == 1 && roll.Live.Items[0].ID != id && roll.TurnID == first.TurnID, id, roll.Live)
	require.That(t, roll.Live.MessageCount == 513 && roll.Live.Items[0].MessageIndex == 513, roll.Live)
	require.That(t, next.Live.MessageCount == 514 && len(next.Live.Items) == 2, next.Live)
	a, b := next.Live.Items[0], next.Live.Items[1]
	require.That(t, a.ID == roll.Live.Items[0].ID && a.MessageIndex == 513 && b.MessageIndex == 514 && b.ID != full.Live.Items[1].ID, a, b)
	require.That(t, first.Live.MessageCount == 1 && first.Live.Items[0].ID == id && first.Live.Items[0].Text == "reply 1" && first.Live.Items[0].MessageIndex == 1, first.Live)
}

func TestPiLiveWindowBytes(t *testing.T) {
	var r runEvents
	translated(t, &r, `{"type":"agent_start"}`)
	first := translated(t, &r, `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"a"},{"type":"text","text":"b"}]}}`)
	require.That(t, first.Live != nil && first.Live.MessageCount == 1 && len(first.Live.Items) == 2, first.Live)
	// Reach the exact byte limit without allocating a multi-megabyte fixture.
	const start = `{"type":"tool_execution_start","toolCallId":"t","toolName":"worker"}`
	r.live.bytes = 2*maxLiveBytes - len(start)
	full := translated(t, &r, start)
	require.That(t, full.Live != nil && full.Live.MessageCount == 1 && len(full.Live.Items) == 3, full.Live)
	progress := translated(t, &r, `{"type":"tool_execution_update","toolCallId":"t","toolName":"worker","partialResult":{"content":"progress"}}`)
	require.That(t, progress.Live != nil && progress.Live.MessageCount == 1 && len(progress.Live.Items) == 1, progress.Live)
	tool := progress.Live.Items[0]
	require.That(t, progress.ItemID == "t" && tool.Running && tool.ToolID == "t" && tool.ID == full.Live.Items[2].ID && tool.MessageIndex == 0, tool)
	next := translated(t, &r, `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"c"},{"type":"text","text":"d"}]}}`)
	require.That(t, next.Live != nil && next.Live.MessageCount == 2 && len(next.Live.Items) == 3, next.Live)
	for i, item := range next.Live.Items[:2] {
		require.That(t, item.MessageIndex == 2 && item.ID != first.Live.Items[i].ID, item)
	}
	require.That(t, next.Live.Items[2].MessageIndex == 0 && next.Live.Items[2].ID == tool.ID, next.Live)
	r.live.bytes = 2 * maxLiveBytes
	last := translated(t, &r, `{"type":"message_end","message":{"role":"assistant","content":"e"}}`)
	require.That(t, last.Live != nil && len(last.Live.Items) == 1, last.Live)
	item := last.Live.Items[0]
	require.That(t, last.Live.MessageCount == 3 && item.MessageIndex == 3 && item.ID != first.Live.Items[0].ID && item.ID != next.Live.Items[0].ID, last.Live)
}

func TestPiLiveRetryWorking(t *testing.T) {
	var r runEvents
	var runs int
	r.live.working.NewExtensions = func() session.WorkingUsageObserver {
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
