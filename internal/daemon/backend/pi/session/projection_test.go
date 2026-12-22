package session

import (
	"encoding/json"
	"fmt"
	"github.com/yaocccc/mogu/internal/require"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"time"
)

func assertFreshProjection(t *testing.T, s *State) {
	t.Helper()
	fresh := *s
	fresh.records = append([]record(nil), s.records...)
	fresh.live = append([]record(nil), s.live...)
	for _, records := range [][]record{fresh.records, fresh.live} {
		for i := range records {
			records[i].projection = nil
		}
	}
	fresh.tools = make(map[string]toolState, len(s.tools))
	for id, item := range s.tools {
		item.argumentCharsKnown = false
		fresh.tools[id] = item
	}
	fresh.project()
	require.Thatf(t, fresh.MessageCount == s.MessageCount && reflect.DeepEqual(fresh.Items, s.Items), "cached projection differs from fresh projection\ncached=%+v\nfresh=%+v", s.Items, fresh.Items)
}

func TestAssistantDiagnosticRequiresTerminalEvidence(t *testing.T) {
	const failed = `{"role":"assistant","content":"transient","stopReason":"error"}`
	for _, update := range []string{
		`{"type":"message_update","assistantMessageEvent":{"type":"error","error":` + failed + `}}`,
		`{"type":"message_update","message":` + failed + `}`,
	} {
		var s State
		apply(&s, update)
		require.That(t, len(s.Items) == 1 && s.Items[0].Text == "transient" && s.Items[0].Error, s.Items)
		id := s.Items[0].ID
		apply(&s, `{"type":"message_end","message":`+failed+`}`)
		require.That(t, len(s.Items) == 2 && s.Items[0].ID == id && s.Items[1].Error &&
			s.Items[1].Text == "Assistant response failed. The reply may be incomplete.", s.Items)
	}
}

func TestAssistantCyberRiskDiagnostic(t *testing.T) {
	const failed = `{"role":"assistant","content":"partial","stopReason":"error","errorMessage":"Codex error: This content was flagged for possible cybersecurity risk. Bearer synthetic-pi-key"}`
	const want = "The model provider blocked this request for possible cybersecurity risk. If you think this was a mistake, contact the provider."
	check := func(s *State) {
		t.Helper()
		require.That(t, len(s.Items) == 2 && s.Items[0].Text == "partial" && s.Items[0].Error, s.Items)
		require.That(t, s.Items[1].Error && s.Items[1].Text == want, s.Items[1].Text)
	}
	var live, history State
	apply(&live, `{"type":"message_update","assistantMessageEvent":{"type":"error","error":`+failed+`}}`)
	check(&live)
	apply(&live, `{"type":"message_end","message":`+failed+`}`)
	check(&live)
	loadTestMessages(t, &history, failed)
	check(&history)
}

func TestAssistantFailureProjection(t *testing.T) {
	var s State
	loadTestMessages(t, &s,
		`{"role":"assistant","content":"done","stopReason":"stop","errorMessage":"not failure evidence"}`,
		`{"role":"assistant","content":"partial","stopReason":"error","errorMessage":{"message":"private"}}`,
		`{"role":"assistant","content":[],"stopReason":"error"}`,
	)
	require.That(t, len(s.Items) == 4 && s.Items[0].Text == "done" && !s.Items[0].Error &&
		s.Items[1].Text == "partial" && s.Items[1].Error, "optional diagnostic changed transcript content")
	for i, item := range s.Items[2:] {
		require.That(t, item.Role == "assistant" && item.MessageIndex == i+2 && item.Error &&
			item.Text == "Assistant response failed. The reply may be incomplete.", "expected a diagnostic from stopReason alone")
	}
}

func TestRunningToolTailMatchesFullProjection(t *testing.T) {
	rng := rand.New(rand.NewPCG(19, 83))
	const update = `{"type":"tool_execution_update","toolCallId":"x",`
	fields := []string{
		`"partialResult":{"content":[{"type":"text","text":"😀 hi"},{"type":"image"}]}`,
		`"partialResult":{"details":{"n":1}}`, `"partialResult":{"details":null}`,
		`"partialResult":{"content":null}`, `"partialResult":{}`, `"partialResult":null`,
		`"args":{"path":"live"}`, `"args":null`, `"isError":false`, `"partialResult":{"isError":true}`,
	}
	for _, history := range []string{
		`{"role":"user","content":"q"}`,
		`{"role":"assistant","content":[{"type":"toolCall","id":"x","name":"read","arguments":{"path":"original"}}]}`,
	} {
		var s State
		loadTestMessages(t, &s, history)
		apply(&s, `{"type":"tool_execution_start","toolCallId":"x"}`)
		checkpoint := s.SnapshotPreparation()
		for i := range 100 {
			ev := json.RawMessage(update + fields[rng.IntN(len(fields))] + `}`)
			old := s.Items
			last := len(old) - 1
			prev := old[last]
			owned := old
			if i%10 == 9 {
				owned = nil
			}
			_, change := s.ApplyRecord(ActorRecord{Raw: ev}, nil, time.Time{}, owned)
			if owned != nil {
				require.That(t, &old[0] == &s.Items[0] && len(change.Unchanged) == last && reflect.DeepEqual(change.Previous, &prev))
			} else {
				require.That(t, change.Previous == nil && &old[0] != &s.Items[0] && reflect.DeepEqual(old[last], prev))
			}
			assertFreshProjection(t, &s)
		}
		require.That(t, !checkpoint.base.tools["x"].HasResult && !checkpoint.base.Items[len(s.Items)-1].HasResult)
		_, _ = s.ApplyRecord(ActorRecord{Raw: json.RawMessage(update + `"partialResult":{"content":"tail"}}`)}, nil, time.Time{}, s.Items)
		_, change := s.ApplyRecord(ActorRecord{Raw: json.RawMessage(`{"type":"tool_execution_update","toolCallId":"other"}`)}, nil, time.Time{}, s.Items)
		require.That(t, change.Previous == nil && s.Items[len(s.Items)-1].ToolID == "other")
		assertFreshProjection(t, &s)
		apply(&s, `{"type":"agent_settled"}`)
		s.ApplyRecord(ActorRecord{Raw: json.RawMessage(update + `"partialResult":{"content":"late"}}`)}, nil, time.Time{}, s.Items)
		require.That(t, toolItem(t, &s, "x").Text == "tail" && !s.tools["x"].Running)
		assertFreshProjection(t, &s)
	}
}

func TestApplyRecordTailPreservesHistoryAndCheckpoints(t *testing.T) {
	var s State
	loadTestMessages(t, &s, `{"role":"user","content":"question"}`, `{"role":"assistant","content":[{"type":"toolCall","id":"t","name":"read","arguments":{}}]}`)
	delta := json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"a"}}`)
	var working WorkingState
	now := time.Unix(1, 0)
	s.ApplyRecord(ActorRecord{Raw: json.RawMessage(`{"type":"agent_start"}`)}, &working, now, nil)
	s.ApplyRecord(ActorRecord{Raw: delta}, &working, now, nil)
	old, checkpoint := s.Items, s.Detached()
	s.ApplyRecord(ActorRecord{Raw: delta}, &working, now, nil)
	s.ApplyRecord(ActorRecord{Raw: delta}, &working, now, nil)
	require.That(t, old[2].Text == "a" && checkpoint.live[0].msg.stream[0].Text == "a" && checkpoint.live[0].projection.blocks[0].item.Text == "a", "mutated published or checkpointed tail")
	require.That(t, reflect.DeepEqual(old[:2], s.Items[:2]) && s.Items[2].Text == "aaa" && working.Parts[0].text == 3, "delta changed the prefix or lost a delta")
	assertFreshProjection(t, &s)

	// Busy can change without a transcript projection. The next delta must
	// recompute the tool's running flag, not copy a stale prefix.
	s.Busy = false
	s.Apply(delta)
	assertFreshProjection(t, &s)
	require.That(t, old[1].Running && !(s.Items[1].Running) && s.Items[2].Text == "aaaa", "stale or mutated tool state")
}

func TestStreamAfterThinkingPreservesOnlyProvenPrefix(t *testing.T) {
	var s State
	streamTestDelta(&s, "thinking_delta", 0, "plan")
	streamTestDelta(&s, "text_start", 1, "")
	delta := json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":1,"delta":"答"}}`)
	_, change := s.ApplyRecord(ActorRecord{Raw: delta}, nil, time.Time{}, nil)
	require.That(t, change.Unchanged == nil && len(s.Items) == 2, "first text must create its own item")
	old := s.Items
	saved := s.Detached()
	_, change = s.ApplyRecord(ActorRecord{Raw: delta}, nil, time.Time{}, nil)
	require.That(t, len(change.Unchanged) == 1 && &change.Unchanged[0] == &old[0] && change.Unchanged[0].Thinking == "plan")
	_, _ = s.ApplyRecord(ActorRecord{Raw: delta}, nil, time.Time{}, nil)
	require.That(t, old[1].Text == "答" && s.Items[1].Text == "答答答")
	assertFreshProjection(t, &saved)
	assertFreshProjection(t, &s)
}

func TestThinkingTailPreservesEarlierProjection(t *testing.T) {
	var s State
	loadTestMessages(t, &s, `{"role":"user","content":"question"}`)
	streamTestDelta(&s, "thinking_delta", 0, "one")
	old := s.Items
	for range 3 {
		streamTestDelta(&s, "thinking_delta", 0, "!")
		assertFreshProjection(t, &s)
	}
	require.That(t, old[1].Thinking == "one" && s.Items[1].Thinking == "one!!!" && s.Items[1].MessageIndex == 2, "lost thinking or changed an earlier projection")
}

func TestProjectionCacheReusesHistoryAndInvalidatesCurrentVersion(t *testing.T) {
	var s State
	loadTestMessages(t, &s,
		`{"role":"user","content":"history"}`,
		`{"role":"assistant","content":[{"type":"toolCall","id":"old","name":"read","arguments":{"path":"a"}}]}`,
		`{"role":"toolResult","toolCallId":"old","content":[{"type":"text","text":"result"}]}`,
	)
	old := make([]*recordProjection, len(s.records))
	for i := range s.records {
		old[i] = s.records[i].projection
	}
	events := []string{
		`{"type":"agent_start"}`,
		`{"type":"message_start","message":{"role":"assistant","timestamp":123,"content":[{"type":"thinking","thinking":"first"}]}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","contentIndex":0,"delta":" next"}}`,
		`{"type":"message_update","message":{"role":"assistant","timestamp":123,"content":[{"type":"text","text":"replacement"},{"type":"toolCall","id":"new","name":"bash","arguments":{"command":"echo 😀"}}]}}`,
		`{"type":"tool_execution_start","toolCallId":"new","toolName":"bash","args":{"command":"echo 😀"}}`,
		`{"type":"tool_execution_update","toolCallId":"new","partialResult":{"content":[{"type":"text","text":"partial"}],"details":{"exitCode":0}}}`,
		`{"type":"tool_execution_end","toolCallId":"new","result":{"content":[{"type":"text","text":"final"}],"isError":true}}`,
		`{"type":"message_end","message":{"role":"toolResult","toolCallId":"new","content":[{"type":"text","text":"authoritative"}],"isError":false}}`,
		`{"type":"message_end","message":{"role":"assistant","timestamp":123,"content":[{"type":"text","text":"done"}]}}`,
		`{"type":"agent_settled"}`,
	}
	for _, event := range events {
		apply(&s, event)
		assertFreshProjection(t, &s)
		for i, p := range old {
			require.Thatf(t, s.records[i].projection == p, "history %d reparsed after %s", i, event)
		}
	}
	require.That(t, strings.Contains(texts(&s), "done") && !strings.Contains(texts(&s), "replacement"), "stale active message projection")
	for _, item := range s.Items {
		require.Thatf(t, item.ToolID != "new" || (!item.Running && !item.Error && item.Text == "authoritative"), "stale tool overlay: %+v", item)
	}
}

func TestProjectionCacheDynamicFlagsAndHiddenRecords(t *testing.T) {
	var s State
	loadTestMessages(t, &s,
		`{"role":"custom","display":false,"content":"hidden"}`,
		`{"role":"assistant","content":[{"type":"text","text":"visible"},{"type":"thinking","thinking":"reason"},{"type":"toolCall","id":"t","name":"read","arguments":{"path":"a"}},{"type":"image"}]}`,
		`{"role":"bashExecution","command":"echo 😀","output":"😀","exitCode":0}`,
		`{"role":"compactionSummary","summary":"summary"}`,
	)
	s.Busy = true
	s.active = s.records[1].id
	s.project()
	p := s.records[1].projection
	require.Thatf(t, s.MessageCount == 3, "hidden record counted: %d", s.MessageCount)
	for _, item := range s.Items {
		if item.Text == "visible" || item.Thinking == "reason" || item.ToolID == "t" {
			require.Thatf(t, item.Running, "missing dynamic running: %+v", item)
		}
	}
	s.Busy = false
	s.active = ""
	s.project()
	require.That(t, s.records[1].projection == p, "dynamic flags unnecessarily invalidated history")
	for _, item := range s.Items {
		require.Thatf(t, !item.Running, "stale running: %+v", item)
	}
	assertFreshProjection(t, &s)
}

func TestProjectionCacheReloadAndBranchRemoval(t *testing.T) {
	var s State
	for _, entries := range []string{
		`{"entries":[{"type":"message","id":"a","parentId":null,"message":{"role":"user","content":"old"}},{"type":"message","id":"b","parentId":"a","message":{"role":"assistant","content":"remove"}}],"leafId":"b"}`,
		`{"entries":[{"type":"message","id":"a","parentId":null,"message":{"role":"user","content":"new"}}],"leafId":"a"}`,
	} {
		require.NoError(t, s.LoadEntries(json.RawMessage(entries)))
		assertFreshProjection(t, &s)
	}
	if s.MessageCount != 1 || !strings.Contains(texts(&s), "new") || strings.Contains(texts(&s), "old") || strings.Contains(texts(&s), "remove") {
		t.Fatalf("stale branch: %s", texts(&s))
	}
}

func TestProjectionCacheReplacesArgumentEstimate(t *testing.T) {
	var s State
	apply(&s, `{"type":"tool_execution_start","toolCallId":"t","toolName":"read","args":{"path":"a"}}`)
	first := s.Items[0].EstimatedTokens
	apply(&s, `{"type":"tool_execution_update","toolCallId":"t","args":{"path":"a much longer path for a replacement argument"},"partialResult":{"content":[{"type":"text","text":"output"}]}}`)
	require.That(t, s.Items[0].EstimatedTokens > first, "argument estimate was not invalidated")
	assertFreshProjection(t, &s)
	apply(&s, `{"type":"tool_execution_end","toolCallId":"t","result":{"content":[]}}`)
	assertFreshProjection(t, &s)
}

func BenchmarkApplyStreamingHistory(b *testing.B) {
	for _, n := range []int{10, 100} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			entries := make([]map[string]any, 0, n*2)
			payload := strings.Repeat("historical payload 😀 ", 1024)
			var parent any
			var leaf string
			for i := 0; i < n; i++ {
				id := fmt.Sprint(i)
				aID, rID := "a"+id, "r"+id
				entries = append(entries,
					map[string]any{"type": "message", "id": aID, "parentId": parent, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "toolCall", "id": id, "name": "write", "arguments": map[string]any{"content": payload}}}}},
					map[string]any{"type": "message", "id": rID, "parentId": aID, "message": map[string]any{"role": "toolResult", "toolCallId": id, "content": []any{map[string]any{"type": "text", "text": payload}}}},
				)
				parent, leaf = rID, rID
			}
			raw, _ := json.Marshal(map[string]any{"entries": entries, "leafId": leaf})
			var s State
			require.NoError(b, s.LoadEntries(raw))
			event := json.RawMessage(`{"type":"message_update","message":{"role":"assistant","timestamp":123,"content":[{"type":"thinking","thinking":"current snapshot"}]}}`)
			s.Apply(event)
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				s.Apply(event)
			}
		})
	}
}

func TestNativeCustomMessageVisibility(t *testing.T) {
	const notice = `{"role":"custom","customType":"fixture","display":false,"content":"fetch completed","timestamp":1}`
	const other = `{"role":"custom","customType":"fixture","display":true,"content":"fetch failed","timestamp":2}`
	for _, source := range []string{"entries", "live"} {
		t.Run(source, func(t *testing.T) {
			var s State
			switch source {
			case "entries":
				require.NoError(t, s.LoadEntries([]byte(`{"entries":[{"type":"message","id":"a","parentId":null,"message":`+notice+`},{"type":"message","id":"b","parentId":"a","message":`+other+`}],"leafId":"b"}`)))
			case "live":
				apply(&s, `{"type":"message_end","message":`+notice+`}`)
				apply(&s, `{"type":"message_end","message":`+other+`}`)
			}
			if strings.Contains(texts(&s), "fetch completed") || !strings.Contains(texts(&s), "fetch failed") {
				t.Fatalf("unexpected transcript: %s", texts(&s))
			}
			require.Thatf(t, s.MessageCount == 1 && len(s.Items) == 1 && s.Items[0].MessageIndex == 1, "notification changed message ordinals: %+v", s.Items)
		})
	}
}
