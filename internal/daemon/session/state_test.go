package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func apply(s *State, v string) bool { return s.Apply(json.RawMessage(v)) }
func texts(s *State) string {
	var b strings.Builder
	for _, i := range s.Items {
		b.WriteString(i.Text)
		b.WriteString(i.Thinking)
		b.WriteByte('\n')
	}
	return b.String()
}

func TestNestedMessageOwnership(t *testing.T) {
	const child = `"role":"toolResult","toolName":"read","toolCallId":"child","content":"private"`
	for _, event := range []string{
		`{"type":"message_end","message":{"parentToolCallId":"parent",` + child + `}}`,
		`{"type":"message_end","parentToolCallId":"parent","message":{` + child + `}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"done","message":{"parentToolCallId":"parent","role":"assistant","content":"private"}}}`,
		`{"type":"message_update","parentToolCallId":"parent","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"private"}}`,
	} {
		var s State
		apply(&s, `{"type":"message_end","message":{"role":"toolResult","toolName":"read","toolCallId":"top","content":"public"}}`)
		apply(&s, event)
		if len(s.Items) != 1 || s.Items[0].ToolID != "top" || s.Items[0].Text != "public" {
			t.Errorf("%s changed parent rows: %v", event, s.Items)
		}
	}
}

func TestNestedMessageReconciliation(t *testing.T) {
	// The inner message stays in the decode cache across ownership changes.
	const msg = `{"role":"toolResult","toolName":"read","toolCallId":"call","content":"data"}`
	var s State
	for _, want := range []int{1, 0, 1} {
		owner := ""
		if want == 0 {
			owner = `"parentToolCallId":"worker",`
		}
		raw := `{"entries":[{"type":"message","id":"one",` + owner + `"message":` + msg + `}],"leafId":"one"}`
		require.NoError(t, s.LoadEntries([]byte(raw)))
		require.That(t, s.Leaf() == "one" && s.MessageCount == 1 && len(s.Items) == want, owner, s.Items)
	}
}

func TestFullBranchKeepsCompactedMessages(t *testing.T) {
	var s State
	raw := `{"entries":[{"type":"message","id":"a","parentId":null,"message":{"role":"user","content":"old request","timestamp":1}},{"type":"message","id":"b","parentId":"a","message":{"role":"assistant","content":[{"type":"text","text":"old answer"}],"timestamp":2}},{"type":"message","id":"sibling","parentId":"a","message":{"role":"assistant","content":"WRONG BRANCH"}},{"type":"compaction","id":"c","parentId":"b","summary":"short summary"},{"type":"message","id":"d","parentId":"c","message":{"role":"user","content":"new request","timestamp":3}}],"leafId":"d"}`
	require.NoError(t, s.LoadEntries([]byte(raw)))
	out := texts(&s)
	for _, want := range []string{"old request", "old answer", "short summary", "new request"} {
		require.Thatf(t, strings.Contains(out, want), "lost %s: %s", want, out)
	}
	require.That(t, !strings.Contains(out, "WRONG"), "sibling leaked")
	require.NoError(t, s.LoadMessages([]byte(`{"messages":[{"role":"compactionSummary","summary":"fallback"}]}`)))
	require.That(t, strings.Contains(texts(&s), "old answer"), "fallback erased history")
	require.NoError(t, s.LoadEntries([]byte(`{"entries":[],"leafId":null}`)))
	require.Thatf(t, len(s.Items) == 0, "null leaf not empty: %+v", s.Items)
}
func TestStreamingLifecycleAndAuthoritativeRefresh(t *testing.T) {
	var s State
	apply(&s, `{"type":"agent_start"}`)
	apply(&s, `{"type":"message_start","message":{"role":"assistant","timestamp":1,"content":[]}}`)
	apply(&s, `{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","contentIndex":0,"delta":"思考"}}`)
	apply(&s, `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":1,"delta":"hello "}}`)
	apply(&s, `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":1,"delta":"世界"}}`)
	if !strings.Contains(texts(&s), "hello 世界") || !strings.Contains(texts(&s), "思考") {
		t.Fatal(texts(&s))
	}
	id := s.Items[1].ID
	apply(&s, `{"type":"agent_end"}`)
	require.That(t, s.Busy, "agent_end ended run")
	s.LoadState([]byte(`{"sessionId":"native","isStreaming":false}`))
	require.That(t, s.Busy, "racing state snapshot ended run")
	apply(&s, `{"type":"message_end","message":{"role":"assistant","timestamp":1,"content":[{"type":"thinking","thinking":"思考"},{"type":"text","text":"authoritative"}]}}`)
	require.Thatf(t, s.Items[1].ID == id && !strings.Contains(texts(&s), "hello"), "not replaced stably: %+v", s.Items)
	require.NoError(t, s.LoadEntries([]byte(`{"entries":[{"type":"message","id":"persisted","parentId":null,"message":{"role":"assistant","timestamp":1,"content":[{"type":"thinking","thinking":"思考"},{"type":"text","text":"authoritative"}]}}],"leafId":"persisted"}`)))
	require.Thatf(t, len(s.Items) == 2 && s.Items[1].ID == id, "refresh duplicated/renamed live message: %+v", s.Items)
	require.That(t, apply(&s, `{"type":"agent_settled"}`) && !s.Busy, "settled lifecycle wrong")
}
func TestToolsQueueAndState(t *testing.T) {
	var s State
	apply(&s, `{"type":"agent_start"}`)
	apply(&s, `{"type":"message_end","message":{"role":"assistant","timestamp":1,"content":[{"type":"toolCall","id":"call1","name":"bash","arguments":{"command":"pwd"}}]}}`)
	apply(&s, `{"type":"tool_execution_start","toolCallId":"call1","toolName":"bash","args":{"command":"pwd"}}`)
	apply(&s, `{"type":"tool_execution_update","toolCallId":"call1","partialResult":{"content":[{"type":"text","text":"partial"}]}}`)
	require.Thatf(t, len(s.Items) == 1 && s.Items[0].Running && s.Items[0].Text == "partial", "bad partial: %+v", s.Items)
	apply(&s, `{"type":"tool_execution_end","toolCallId":"call1","isError":true,"result":{"content":[{"type":"text","text":"final"}]}}`)
	apply(&s, `{"type":"message_end","message":{"role":"toolResult","toolCallId":"call1","toolName":"bash","isError":true,"timestamp":2,"content":[{"type":"text","text":"final"}]}}`)
	require.Thatf(t, len(s.Items) == 1 && !(s.Items[0].Running) && s.Items[0].Error && string(s.Items[0].Arguments) == `{"command":"pwd"}`, "duplicate/bad tool: %+v", s.Items)
	apply(&s, `{"type":"queue_update","steering":["steer"],"followUp":["later"]}`)
	require.That(t, len(s.Steering) == 1 && len(s.FollowUp) == 1, "queue missing")
	require.NoError(t, s.LoadStats([]byte(`{"tokens":{"input":20,"output":5,"cacheRead":2,"cacheWrite":3},"cost":0,"contextUsage":{"tokens":null,"percent":null,"contextWindow":1000}}`)))
	require.Thatf(t, s.Stats.Total == 30 && s.Stats.HasCost && s.Stats.ContextTokens == nil, "stats: %+v", s.Stats)
}
func TestSameTimestampMessagesRemainDistinct(t *testing.T) {
	var s State
	apply(&s, `{"type":"message_end","message":{"role":"user","timestamp":1,"content":"one"}}`)
	apply(&s, `{"type":"message_end","message":{"role":"user","timestamp":1,"content":"two"}}`)
	require.Thatf(t, len(s.Items) == 2, "timestamp collision lost message: %+v", s.Items)
	require.NoError(t, s.LoadEntries([]byte(`{"entries":[{"type":"message","id":"a","parentId":null,"message":{"role":"user","timestamp":1,"content":"one"}},{"type":"message","id":"b","parentId":"a","message":{"role":"user","timestamp":1,"content":"two"}}],"leafId":"b"}`)))
	require.Thatf(t, len(s.Items) == 2 && s.Items[0].ID != s.Items[1].ID, "refresh collided: %+v", s.Items)
}

func TestRefreshDoesNotEraseLiveTail(t *testing.T) {
	var s State
	base := []byte(`{"entries":[{"type":"message","id":"a","parentId":null,"message":{"role":"user","timestamp":1,"content":"persisted"}}],"leafId":"a"}`)
	require.NoError(t, s.LoadEntries(base))
	apply(&s, `{"type":"agent_start"}`)
	apply(&s, `{"type":"message_start","message":{"role":"assistant","timestamp":2,"content":[]}}`)
	apply(&s, `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"live tail"}}`)
	require.NoError(t, s.LoadEntries(base))
	require.Thatf(t, strings.Contains(texts(&s), "live tail") && s.Busy, "refresh regressed stream: %+v", s)
}

func TestInvalidBranchRejected(t *testing.T) {
	for _, raw := range []string{`{"entries":[],"leafId":"missing"}`, `{"entries":[{"id":"a","parentId":"a"}],"leafId":"a"}`} {
		var s State
		require.Thatf(t, s.LoadEntries([]byte(raw)) != nil, "accepted %s", raw)
	}
}
func TestSessionFilesReadOnlyAndIncompleteTail(t *testing.T) {
	root := t.TempDir()
	cwd := t.TempDir()
	dir := filepath.Join(root, "sessions", "encoded")
	os.MkdirAll(dir, 0700)
	path := filepath.Join(dir, "session.jsonl")
	header, _ := json.Marshal(map[string]any{"type": "session", "id": "native-id", "cwd": cwd})
	data := string(header) + "\n" + `{"type":"message","id":"a","parentId":null,"message":{"role":"user","content":"你好","timestamp":1}}` + "\n" + `{"type":"session_info","id":"b","parentId":"a","name":"test session"}` + "\n" + `{"type":"message"`
	os.WriteFile(path, []byte(data), 0600)
	raw, err := readEntriesFile(path)
	require.NoError(t, err)
	var s State
	require.NoError(t, s.LoadEntries(raw))
	require.That(t, strings.Contains(texts(&s), "你好"), "missing utf8")
	list, err := List(root, cwd)
	require.Thatf(t, err == nil && len(list) == 1 && list[0].Name == "test session" && list[0].FirstMessage == "你好", "list %+v %v", list, err)
	other, err := List(root, t.TempDir())
	require.That(t, err == nil && len(other) == 0, "cwd filter failed")
	after, _ := os.ReadFile(path)
	require.That(t, string(after) == data, "history modified")
}

func TestDisplayNamePrefersExplicitThenFirstUserInput(t *testing.T) {
	s := State{Items: []Item{{Role: "system", Text: "summary"}, {Role: "assistant", Text: "answer"}, {Role: "user", Text: "first input\ncontinued"}, {Role: "user", Text: "second input"}}}
	got := DisplayName(s)
	require.That(t, got == "first input\ncontinued", got)
	require.That(t, s.Name == "", "display fallback changed saved name")
	s.Name = "Explicit name"
	require.That(t, DisplayName(s) == s.Name, "explicit name must supersede preview")
	require.That(t, DisplayName(State{}) == "", "empty session must remain blank")
}
