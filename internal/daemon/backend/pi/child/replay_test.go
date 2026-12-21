package child

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/extensions/subsession"
	"github.com/yaocccc/mogu/internal/require"
)

func TestReplayIncrementalMatchesFull(t *testing.T) {
	thinking := strings.Replace(delta("plan"), "text_delta", "thinking_delta", 1)
	answer := strings.Replace(delta("答"), `"contentIndex":0`, `"contentIndex":1`, 1)
	incremental := subsession.NewReplay(&Replay{})
	var all []json.RawMessage
	for i, batch := range [][]json.RawMessage{
		records(header, start, user, thinking),
		records(thinking),
		records(answer),
		records(answer, answer),
		records(answer),
		records(`{"type":"tool_execution_start","toolCallId":"t","toolName":"read","args":{"path":"a"}}`),
		records(answer),
		records(`{"type":"message_update","message":{"role":"assistant","content":[{"type":"text","text":"snapshot"},{"type":"toolCall","id":"t","name":"read"}]},"assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"ignored"}}`),
		records(`{"type":"tool_execution_end","toolCallId":"t","result":{"content":[{"type":"text","text":"result"}],"details":{"ok":true}}}`),
		records(reply, end),
	} {
		all = append(all, batch...)
		full := subsession.NewReplay(&Replay{})
		full.Apply(subsession.ReplayRead{Batch: subsession.Batch{Reset: true, Records: all}})
		incremental.Apply(subsession.ReplayRead{Batch: subsession.Batch{Records: batch}})
		require.NoError(t, full.Err)
		require.NoError(t, incremental.Err)
		got, want := incremental.View(), full.View()
		require.Thatf(t, reflect.DeepEqual(got.Items, want.Items) && got.MessageCount == want.MessageCount && got.Cwd == want.Cwd && incremental.Busy() == full.Busy() && incremental.Status == full.Status && incremental.Stopped == full.Stopped && incremental.Incomplete == full.Incomplete, "batch %d: incremental %+v, full %+v", i, got.Items, want.Items)
		if i == 5 {
			last := got.Items[len(got.Items)-1]
			require.That(t, last.ToolID == "t" && last.MessageIndex == 0, "unattributed tool disappeared")
		}
	}
}

func TestReplayTailIsolationAndReplacement(t *testing.T) {
	r := subsession.NewReplay(&Replay{})
	r.Apply(subsession.ReplayRead{Batch: subsession.Batch{Records: records(header, start, user, delta("a"))}})
	published := r.View()
	r.Apply(subsession.ReplayRead{Batch: subsession.Batch{Records: records(delta("b"))}})
	require.That(t, r.TailOnly() && published.Items[1].Text == "a")
	items, tail := r.ItemParts()
	require.That(t, &items[0] == &published.Items[0] && tail.Item().Text == "ab", "delta copied or mutated the base")
	base := r
	for _, suffix := range []string{"left", "right"} {
		t.Run(suffix, func(t *testing.T) {
			t.Parallel()
			next := base
			next.Apply(subsession.ReplayRead{Err: context.DeadlineExceeded})
			next.Apply(subsession.ReplayRead{Batch: subsession.Batch{Records: records(delta(suffix))}})
			require.NoError(t, next.Err)
			require.That(t, next.TailOnly() && next.View().Items[1].Text == "ab"+suffix)
			next.Apply(subsession.ReplayRead{Batch: subsession.Batch{Records: records(delta("discard"), `{"type":"worker_transcript_header","entries":false}`)}})
			require.That(t, errors.Is(next.Err, subsession.ErrInvalid) && next.View().Items[1].Text == "ab"+suffix)
			require.That(t, base.View().Items[1].Text == "ab" && published.Items[1].Text == "a")
		})
	}
	r.Apply(subsession.ReplayRead{Batch: subsession.Batch{Reset: true}})
	require.That(t, r.View().Items[1].Text == "ab")
	r.Apply(subsession.ReplayRead{Batch: subsession.Batch{Records: records(header, start, delta("new"))}})
	require.NoError(t, r.Err)
	require.That(t, !r.TailOnly() && text(&r) == "assistant:new|")
}

func TestReplayToolReattributedInInheritedPrefix(t *testing.T) {
	const fork = `{"type":"worker_transcript_header","entries":[` +
		`{"type":"message","id":"a","parentId":null,"message":{"role":"assistant","content":[{"type":"toolCall","id":"t","name":"read"}]}},` +
		`{"type":"message","id":"b","parentId":"a","message":{"role":"user","content":"hidden"}}]}`
	r := subsession.NewReplay(&Replay{})
	r.Apply(subsession.ReplayRead{Batch: subsession.Batch{Records: records(fork, start, user)}})
	require.That(t, text(&r) == "user:CHILD_PROMPT|")
	r.Apply(subsession.ReplayRead{Batch: subsession.Batch{Records: records(`{"type":"message_end","message":{"role":"toolResult","toolCallId":"t","content":[{"type":"text","text":"ok"}]}}`)}})
	require.NoError(t, r.Err)
	require.That(t, text(&r) == "tool:ok|user:CHILD_PROMPT|")
}
