package session

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func toolItem(t *testing.T, s *State, id string) Item {
	t.Helper()
	var found []Item
	for _, it := range s.Items {
		if it.ToolID == id {
			found = append(found, it)
		}
	}
	if len(found) != 1 {
		t.Fatalf("want one tool %q, got %#v", id, s.Items)
	}
	return found[0]
}
func loadToolHistory(t *testing.T, s *State, details string) {
	t.Helper()
	raw := `{"entries":[{"id":"a","type":"message","parentId":null,"message":{"role":"assistant","content":[{"type":"toolCall","id":"edit1","name":"edit","arguments":{"path":"main.go","edits":[{"oldText":"a","newText":"b"}]}}]}},{"id":"b","type":"message","parentId":"a","message":{"role":"toolResult","toolCallId":"edit1","toolName":"edit","content":[{"type":"text","text":"saved"}]` + details + `}}],"leafId":"b"}`
	require.NoError(t, s.LoadEntries([]byte(raw)))
}
func TestToolHistoryDetailsAndFallback(t *testing.T) {
	var s State
	loadToolHistory(t, &s, `,"details":{"diff":"-1 a\n+1 b","patch":"@@ -1 +1 @@\n-a\n+b","firstChangedLine":1}`)
	it := toolItem(t, &s, "edit1")
	if !it.HasResult || it.Running || it.Error || !strings.Contains(string(it.Details), "firstChangedLine") || !strings.Contains(string(it.Arguments), "edits") {
		t.Fatalf("lost semantic fields: %#v", it)
	}
	before := it.EstimatedTokens
	require.That(t, before != 0, "missing estimate")
	loadToolHistory(t, &s, "")
	it = toolItem(t, &s, "edit1")
	require.That(t, strings.Contains(string(it.Details), "patch") && it.EstimatedTokens == before, "refresh erased details or counted details as payload")
	loadToolHistory(t, &s, `,"details":null`)
	require.That(t, string(toolItem(t, &s, "edit1").Details) == "null", "explicit null must clear details")
	var fallback State
	require.NoError(t, fallback.LoadMessages([]byte(`{"messages":[{"role":"toolResult","toolCallId":"x","content":"legacy","details":{"diff":"+1 legacy"},"isError":true}]}`)))
	it = toolItem(t, &fallback, "x")
	require.Thatf(t, it.HasResult && it.Error && strings.Contains(string(it.Details), "legacy"), "fallback lost details: %#v", it)
}
func TestToolPartialFinalAndMessageProjection(t *testing.T) {
	var s State
	apply(&s, `{"type":"tool_execution_start","toolCallId":"edit1","toolName":"edit","args":{"path":"main.go"}}`)
	if it := toolItem(t, &s, "edit1"); it.HasResult || !it.Running {
		t.Fatal("bare call marked as result")
	}
	apply(&s, `{"type":"tool_execution_update","toolCallId":"edit1","partialResult":{"content":[{"type":"text","text":"partial"}],"details":{"diff":"+1 partial"},"isError":true}}`)
	it := toolItem(t, &s, "edit1")
	require.Thatf(t, it.HasResult && it.Running && it.Error, "partial: %#v", it)
	apply(&s, `{"type":"tool_execution_end","toolCallId":"edit1","result":{"content":[{"type":"text","text":"final"}],"details":{"diff":"+1 final","patch":"patch"},"isError":true},"isError":false}`)
	it = toolItem(t, &s, "edit1")
	require.Thatf(t, !it.Running && !it.Error && it.Text == "final" && strings.Contains(string(it.Arguments), "main.go"), "final/outer error: %#v", it)
	apply(&s, `{"type":"tool_execution_update","toolCallId":"edit1","partialResult":{"content":"late partial","details":{"diff":"old"}}}`)
	if it = toolItem(t, &s, "edit1"); it.Running || it.Text != "final" || !strings.Contains(string(it.Details), "patch") {
		t.Fatal("late partial regressed final")
	}
	apply(&s, `{"type":"message_end","message":{"role":"toolResult","toolCallId":"edit1","content":[]}}`)
	it = toolItem(t, &s, "edit1")
	if it.Text != "" || !it.HasResult || !strings.Contains(string(it.Details), "patch") {
		t.Fatalf("empty final must replace content but retain omitted details: %#v", it)
	}
	apply(&s, `{"type":"agent_settled"}`)
	loadToolHistory(t, &s, `,"details":{"diff":"saved diff"}`)
	it = toolItem(t, &s, "edit1")
	if it.Text != "saved" || !strings.Contains(string(it.Details), "saved diff") || !strings.Contains(string(it.Arguments), "edits") {
		t.Fatalf("saved history not authoritative: %#v", it)
	}
}
func TestToolMessageOnlyAndMissingFinalFields(t *testing.T) {
	var s State
	apply(&s, `{"type":"message_start","message":{"role":"toolResult","toolCallId":"x","content":"starting","details":{"diff":"partial"}}}`)
	require.That(t, toolItem(t, &s, "x").Running, "message_start incorrectly final")
	apply(&s, `{"type":"message_end","message":{"role":"toolResult","toolCallId":"x","content":"complete","details":{"diff":"complete"},"isError":true}}`)
	apply(&s, `{"type":"message_start","message":{"role":"toolResult","toolCallId":"x","content":"late"}}`)
	it := toolItem(t, &s, "x")
	require.Thatf(t, !it.Running && it.Error && it.Text == "complete", "message result regressed: %#v", it)
	var exec State
	apply(&exec, `{"type":"tool_execution_update","toolCallId":"x","partialResult":{"content":"known","details":{"diff":"known"},"isError":true}}`)
	apply(&exec, `{"type":"tool_execution_end","toolCallId":"x","result":{}}`)
	apply(&exec, `{"type":"message_end","message":{"role":"toolResult","toolCallId":"x"}}`)
	it = toolItem(t, &exec, "x")
	require.Thatf(t, it.Text == "known" && it.Error && strings.Contains(string(it.Details), "known") && !it.Running, "omitted final fields lost: %#v", it)
}
func TestHistoricalToolTokenEstimateUTF16AndImages(t *testing.T) {
	var s State
	apply(&s, `{"type":"tool_execution_start","toolCallId":"x","args":{"path":"\ud83d\ude00中"}}`)
	apply(&s, `{"type":"tool_execution_end","toolCallId":"x","result":{"content":[{"type":"text","text":"😀"},{"type":"text","text":"中"},{"type":"image","mimeType":"image/png","data":"AAAA"}],"details":{"huge":"this must not count"}}}`)
	it := toolItem(t, &s, "x")
	require.Thatf(t, it.EstimatedTokens == 1205, "expected ceil(14/4)+ceil(4803/4)=1205, got %d", it.EstimatedTokens)
	require.That(t, !strings.Contains(it.Text, "AAAA") && strings.Contains(it.Text, "[image]"), "image must retain placeholder, not base64")
	var saved State
	require.NoError(t, saved.LoadMessages([]byte(`{"messages":[{"role":"assistant","content":[{"type":"toolCall","id":"x","name":"read","arguments":{"path":"😀中"}}]},{"role":"toolResult","toolCallId":"x","content":[{"type":"text","text":"😀"},{"type":"text","text":"中"},{"type":"image","mimeType":"image/png","data":"AAAA"}],"details":{"mimeType":"image/png"}}]}`)))
	if got := toolItem(t, &saved, "x"); got.EstimatedTokens != it.EstimatedTokens || !strings.Contains(string(got.Details), "image/png") {
		t.Fatalf("history/live estimate mismatch: %#v", got)
	}
	for raw, want := range map[string]int{`{}`: 2, `null`: 2, `{"s":"<>&\u2028😀"}`: 14, `{"n":1e20}`: 27, `[true,false,null]`: 17, `{"s":"\n\u000b"}`: 16} {
		if got := argumentChars(json.RawMessage(raw)); got != want {
			t.Errorf("stringify length %s: %d != %d", raw, got, want)
		}
	}
	var bash State
	require.NoError(t, bash.LoadMessages([]byte(`{"messages":[{"role":"bashExecution","command":"echo 😀","output":"ok\n","exitCode":7}]}`)))
	it = bash.Items[0]
	require.Thatf(t, it.EstimatedTokens == 3 && it.HasResult && it.Error && strings.Contains(string(it.Details), "7"), "bash estimate/details: %#v", it)
}

func TestNestedToolEventsDoNotLeakIntoLaterTurns(t *testing.T) {
	var s State
	apply(&s, `{"type":"agent_start"}`)
	apply(&s, `{"type":"tool_execution_start","toolCallId":"parent","toolName":"codemode"}`)
	for _, event := range []string{
		`{"type":"tool_execution_start","toolCallId":"child","parentToolCallId":"parent","toolName":"read"}`,
		`{"type":"tool_execution_update","toolCallId":"child","parentToolCallId":"parent","toolName":"read","partialResult":{"content":[{"type":"text","text":"partial"}]}}`,
		`{"type":"tool_execution_end","toolCallId":"child","parentToolCallId":"parent","toolName":"read","result":{"content":[{"type":"text","text":"done"}]}}`,
	} {
		apply(&s, event)
		if len(s.Items) != 1 || s.Items[0].ToolID != "parent" || len(s.tools) != 1 || len(s.toolIDs) != 1 {
			t.Fatalf("nested event created top-level tools: %+v", s.Items)
		}
	}
	apply(&s, `{"type":"message_end","message":{"role":"assistant","content":[{"type":"toolCall","id":"parent","name":"codemode","arguments":{}}]}}`)
	apply(&s, `{"type":"tool_execution_end","toolCallId":"parent","toolName":"codemode","result":{"content":[{"type":"text","text":"done"}],"details":{"calls":[{"name":"read"}]}}}`)
	apply(&s, `{"type":"agent_settled"}`)
	apply(&s, `{"type":"message_end","message":{"role":"user","content":"next question"}}`)
	apply(&s, `{"type":"agent_start"}`)
	require.Thatf(t, len(s.Items) == 2 && s.Items[1].Role == "user", "old nested tools appeared after new question: %+v", s.Items)
	require.That(t, len(s.Items[0].Details) != 0, "parent lost nested call details")
	apply(&s, `{"type":"tool_execution_start","toolCallId":"next","toolName":"bash"}`)
	require.That(t, len(s.Items) == 3 && s.Items[2].ToolID == "next", "top-level early tool start was lost")
}

func TestRunEndFreezesPartialToolsAndAssistant(t *testing.T) {
	for _, mode := range []string{"writer", "settled", "batch"} {
		t.Run(mode, func(t *testing.T) {
			var s State
			events := []json.RawMessage{
				[]byte(`{"type":"agent_start"}`),
				[]byte(`{"type":"message_start","message":{"role":"assistant","content":[{"type":"text","text":"answer"},{"type":"toolCall","id":"call","name":"read","arguments":{}}]}}`),
				[]byte(`{"type":"tool_execution_update","toolCallId":"exec","partialResult":{"content":"partial","details":{"line":1}}}`),
				[]byte(`{"type":"message_start","message":{"role":"toolResult","toolCallId":"result","content":"unfinished"}}`),
			}
			settled := []byte(`{"type":"agent_settled"}`)
			if mode == "batch" {
				require.That(t, s.ApplyBatch(append(events, settled)))
			} else {
				s.ApplyBatch(events)
				old, checkpoint := s.Items, s.Detached()
				if mode == "writer" {
					s.WriterStopped()
				} else {
					require.That(t, s.Apply(settled))
				}
				for _, it := range old {
					require.Thatf(t, it.Running, "changed earlier item %q", it.ID)
				}
				assertFreshProjection(t, &checkpoint)
			}
			require.That(t, !s.Busy && len(s.Items) == 4 && s.Items[0].Text == "answer")
			for _, it := range s.Items {
				require.Thatf(t, !it.Running, "%q still running", it.ID)
			}
			require.That(t, s.ForkCheckpoint().records[1].msg.partial, "partial result became forkable")
			assertFreshProjection(t, &s)
			apply(&s, `{"type":"agent_start"}`)
			apply(&s, `{"type":"tool_execution_update","toolCallId":"exec","partialResult":{"content":"late"}}`)
			apply(&s, `{"type":"tool_execution_start","toolCallId":"new"}`)
			it := toolItem(t, &s, "exec")
			require.That(t, !it.Running && it.Text == "partial" && string(it.Details) == `{"line":1}`)
			it = toolItem(t, &s, "call")
			require.That(t, !it.Running && !it.HasResult && toolItem(t, &s, "new").Running)
			it = toolItem(t, &s, "result")
			require.That(t, !it.Running && it.Text == "unfinished")
		})
	}
}

func TestPersistedToolsReleaseOnlyRedundantOverlays(t *testing.T) {
	var s State
	apply(&s, `{"type":"tool_execution_start","toolCallId":"first"}`)
	apply(&s, `{"type":"tool_execution_start","toolCallId":"edit1","toolName":"edit","args":{"path":"live.go"}}`)
	apply(&s, `{"type":"tool_execution_end","toolCallId":"edit1","result":{"content":"live","details":{"diff":"live"},"isError":true}}`)
	apply(&s, `{"type":"tool_execution_start","toolCallId":"last"}`)
	checkpoint := s.SnapshotPreparation()
	loadToolHistory(t, &s, "")
	require.That(t, toolItem(t, &s, "edit1").Error, "lost live-only error")
	loadToolHistory(t, &s, `,"isError":false`)
	require.That(t, len(s.tools) == 2 && strings.Join(s.toolIDs, ",") == "first,last", "retained redundant overlay")
	require.That(t, len(checkpoint.base.tools) == 3 && checkpoint.base.toolIDs[1] == "edit1")
	apply(&s, `{"type":"tool_execution_update","toolCallId":"edit1","partialResult":{"content":"late"}}`)
	loadToolHistory(t, &s, `,"isError":false`)
	it := toolItem(t, &s, "edit1")
	require.That(t, !it.Error && !it.Running && it.Text == "saved" && strings.Contains(string(it.Arguments), "edits") && string(it.Details) == `{"diff":"live"}`)
	require.That(t, len(s.tools) == 2 && s.Items[1].ToolID == "first" && s.Items[2].ToolID == "last")
	assertFreshProjection(t, &s)
}

func TestReleasedToolRejectsLateProgress(t *testing.T) {
	var s State
	apply(&s, `{"type":"tool_execution_start","toolCallId":"edit1"}`)
	_, change := s.ApplyActorBatch([]json.RawMessage{[]byte(`{"type":"tool_execution_update","toolCallId":"edit1","partialResult":{"content":"working"}}`)}, nil, time.Time{}, s.Items)
	require.That(t, change.Previous != nil && s.Items[0].Running)
	apply(&s, `{"type":"tool_execution_end","toolCallId":"edit1","result":{"content":"done"}}`)
	loadToolHistory(t, &s, "")
	require.That(t, len(s.tools) == 0 && len(s.toolIDs) == 0)

	raw := []byte(`{"type":"tool_execution_update","toolCallId":"edit1","partialResult":{"content":"late","isError":true,"details":{"diff":"stale"}}}`)
	var event LiveEvent
	require.NoError(t, json.Unmarshal(raw, &event))
	_, change = s.ApplyActorRecords([]ActorRecord{{Raw: raw, Decoded: &event}}, nil, time.Time{}, s.Items)
	require.That(t, change.Previous == nil)
	it := toolItem(t, &s, "edit1")
	require.Thatf(t, !it.Running && !it.Error && it.Text == "saved" && len(it.Details) == 0, "late progress changed saved tool: %+v", it)
	require.That(t, len(s.tools) == 0 && len(s.toolIDs) == 0)

	apply(&s, `{"type":"tool_execution_end","toolCallId":"edit1","result":{"isError":true,"details":{"diff":"final"}}}`)
	it = toolItem(t, &s, "edit1")
	require.That(t, it.Error && string(it.Details) == `{"diff":"final"}` && it.Text == "saved")

	require.NoError(t, s.LoadEntries([]byte(`{"entries":[]}`)))
	apply(&s, `{"type":"tool_execution_start","toolCallId":"edit1"}`)
	require.That(t, toolItem(t, &s, "edit1").Running, "new branch inherited a completed tool")
}

func TestStoppedToolsAcceptOnlyFinalResults(t *testing.T) {
	var s State
	apply(&s, `{"type":"agent_start"}`)
	apply(&s, `{"type":"tool_execution_update","toolCallId":"x","partialResult":{"content":"partial","details":{"line":1}}}`)
	apply(&s, `{"type":"message_start","message":{"role":"toolResult","toolCallId":"y","content":"partial"}}`)
	s.WriterStopped()
	require.That(t, !s.tools["x"].final && !s.tools["x"].Running)
	apply(&s, `{"type":"agent_start"}`)
	apply(&s, `{"type":"message_start","message":{"role":"toolResult","toolCallId":"y","content":"late"}}`)
	apply(&s, `{"type":"tool_execution_update","toolCallId":"y","partialResult":{"content":"late"}}`)
	it := toolItem(t, &s, "y")
	require.That(t, !it.Running && it.Text == "partial")
	apply(&s, `{"type":"message_end","message":{"role":"toolResult","toolCallId":"y","content":"complete"}}`)
	apply(&s, `{"type":"tool_execution_end","toolCallId":"x","result":{"content":"complete"}}`)
	require.That(t, toolItem(t, &s, "y").Text == "complete" && !s.live[0].msg.partial)
	it = toolItem(t, &s, "x")
	require.That(t, !it.Running && it.Text == "complete" && string(it.Details) == `{"line":1}`)
}

func TestStoppedToolDoesNotRestartAfterPersistence(t *testing.T) {
	var s State
	apply(&s, `{"type":"tool_execution_update","toolCallId":"edit1","partialResult":{"content":"pending","isError":true}}`)
	s.WriterStopped()
	loadToolHistory(t, &s, "")
	apply(&s, `{"type":"agent_start"}`)
	apply(&s, `{"type":"tool_execution_update","toolCallId":"edit1","partialResult":{"content":"late","isError":false}}`)
	apply(&s, `{"type":"message_start","message":{"role":"toolResult","toolCallId":"edit1","content":"late"}}`)
	it := toolItem(t, &s, "edit1")
	require.Thatf(t, !it.Running && it.Error && it.Text == "saved", "late partial replaced history: %+v", it)
}

func TestConcurrentPreparationRetainsMissingToolFields(t *testing.T) {
	var s State
	apply(&s, `{"type":"tool_execution_end","toolCallId":"x","toolName":"read","args":{"path":"file"},"result":{"content":"live","details":{"line":1},"isError":true}}`)
	p := s.SnapshotPreparation()
	const result = `{"id":"r","parentId":"a","type":"message","message":{"role":"toolResult","toolCallId":"x","content":"saved","isError":false}}`
	var wg sync.WaitGroup
	for _, args := range []string{"", `,"arguments":{"path":"file"}`} {
		wg.Go(func() {
			raw := `{"entries":[{"id":"a","parentId":null,"type":"message","message":{"role":"assistant","content":[{"type":"toolCall","id":"x","name":"read"` + args + `}]}},` + result + `]}`
			for range 10 {
				next, err := p.Prepare(nil, []byte(raw), nil)
				if err != nil {
					t.Error(err)
					return
				}
				it := next.state.Items[0]
				if it.Text != "saved" || it.Error || string(it.Arguments) != `{"path":"file"}` || string(it.Details) != `{"line":1}` || (len(next.state.tools) == 0) != (args != "") {
					t.Errorf("incorrect tool reconciliation: %+v, overlays=%d", it, len(next.state.tools))
					return
				}
			}
		})
	}
	wg.Wait()
	require.That(t, len(p.base.tools) == 1 && len(p.base.toolIDs) == 1 && p.base.toolIDs[0] == "x")
}
