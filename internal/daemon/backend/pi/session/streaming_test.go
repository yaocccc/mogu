package session

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func streamTestDelta(s *State, kind string, index int, value any) {
	event := map[string]any{"type": kind, "contentIndex": index}
	switch kind {
	case "text_end", "thinking_end":
		event["content"] = value
	case "toolcall_start":
		event["id"], event["toolName"] = "tool", "write"
	case "toolcall_end":
		event["toolCall"] = value
	default:
		event["delta"] = value
	}
	raw, _ := json.Marshal(map[string]any{"type": "message_update", "assistantMessageEvent": event})
	s.Apply(raw)
}

func TestStreamedBlocksWireProjectionAndVersionIsolation(t *testing.T) {
	t.Parallel()
	var state State
	apply(&state, `{"type":"message_start","message":{"role":"assistant","timestamp":1,"content":[]}}`)
	steps := []struct {
		kind  string
		index int
		value any
	}{
		{"text_start", 0, ""},
		{"text_delta", 0, "hello \"世界\"\n"},
		{"text_delta", 0, "👩🏽‍💻"},
		{"thinking_start", 1, ""},
		{"thinking_delta", 1, "think"},
		{"toolcall_start", 2, ""},
		{"toolcall_delta", 2, `{"path":"a.txt","content":"first\n中`},
		{"toolcall_delta", 2, `文\ud83d`},
		{"toolcall_delta", 2, `\ude00`},
		{"toolcall_end", 2, map[string]any{"type": "toolCall", "id": "tool", "name": "write", "arguments": map[string]any{"path": "a.txt", "content": "final", "unknown": true}}},
		{"thinking_end", 1, "authoritative thinking"},
		{"text_end", 0, "authoritative text"},
		// Replacing an earlier block must not mutate a previously published
		// slice, even when its backing array has spare capacity.
		{"text_delta", 0, " suffix"},
	}
	for _, step := range steps {
		t.Run(step.kind, func(t *testing.T) {
			previous := state.live[0].msg
			before, err := json.Marshal(previous)
			require.NoError(t, err)
			oldItems := append([]Item(nil), state.Items...)
			beforeItems, _ := json.Marshal(oldItems)
			streamTestDelta(&state, step.kind, step.index, step.value)
			after, _ := json.Marshal(previous)
			require.That(t, bytes.Equal(before, after), "delta changed an earlier message version")
			afterItems, _ := json.Marshal(oldItems)
			require.That(t, bytes.Equal(beforeItems, afterItems), "delta changed published items")
			current := state.live[0].msg
			require.That(t, current.stream != nil && current.Content == nil, "delta did not replace raw content with authoritative blocks")
			raw, err := json.Marshal(current)
			require.NoError(t, err)
			var decoded message
			require.NoError(t, json.Unmarshal(raw, &decoded))
			require.That(t, decoded.stream == nil && keyOf(current) == keyOf(decoded), "streamed and wire content identities differ")
			wire := record{id: state.live[0].id, msg: decoded}
			require.That(t, reflect.DeepEqual(wire.project(), state.live[0].projection), "streamed and wire projections differ")
		})
	}
	require.That(t, strings.Contains(texts(&state), "authoritative text suffix") && strings.Contains(texts(&state), "authoritative thinking"), "terminal block content did not replace deltas")
}

func TestStreamedContentSnapshotAndTerminalReplacement(t *testing.T) {
	t.Parallel()
	for _, terminal := range []string{"message_update", "message_end", "done", "error"} {
		t.Run(terminal, func(t *testing.T) {
			var state State
			streamTestDelta(&state, "text_delta", 0, "old delta")
			msg := json.RawMessage(`{"role":"assistant","timestamp":1,"stopReason":"stop","content":[{"type":"text","text":"replacement","signature":{"future":true}}]}`)
			var raw []byte
			if terminal == "done" || terminal == "error" {
				field := "message"
				if terminal == "error" {
					field = "error"
				}
				raw, _ = json.Marshal(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": terminal, field: msg}})
			} else {
				raw, _ = json.Marshal(map[string]any{"type": terminal, "message": msg})
			}
			state.Apply(raw)
			require.That(t, len(state.live) == 1 && state.live[0].msg.stream == nil && !(strings.Contains(texts(&state), "old delta")) && strings.Contains(texts(&state), "replacement"), "authoritative snapshot did not replace in-flight blocks")
			encoded, _ := json.Marshal(state.live[0].msg)
			require.That(t, bytes.Contains(encoded, []byte(`"signature":{"future":true}`)), "snapshot raw content lost an unknown field")
			require.That(t, terminal == "message_update" || state.active == "", "terminal event left assistant active")
		})
	}
}

func TestStreamedContentReconcilesWithNativeHistory(t *testing.T) {
	t.Parallel()
	var state State
	require.NoError(t, state.LoadEntries(json.RawMessage(preparedHistory)))
	streamTestDelta(&state, "text_delta", 0, "first")
	streamTestDelta(&state, "text_delta", 0, " second")
	alias := state.live[0].id
	messageBytes, err := json.Marshal(state.live[0].msg)
	require.NoError(t, err)
	snapshot := json.RawMessage(`{"entries":[` +
		`{"id":"u","type":"message","parentId":null,"message":{"role":"user","content":"hello"}},` +
		`{"id":"a","type":"message","parentId":"u","message":{"role":"assistant","content":"old","stopReason":"stop"}},` +
		`{"id":"next","type":"message","parentId":"a","message":` + string(messageBytes) + `}],"leafId":"next"}`)
	require.NoError(t, state.LoadEntries(snapshot))
	require.That(t, len(state.live) == 0 && len(state.records) == 3 && state.records[2].id == alias && state.records[2].entryID == "next", "native reconciliation duplicated or renamed the streamed record")
	require.That(t, strings.Count(texts(&state), "first second") == 1, "reconciled transcript lost or duplicated streamed content")
}

func TestStreamedToolArgumentsUseAccumulatedDeltas(t *testing.T) {
	t.Parallel()
	var state State
	event := func(fields map[string]any) {
		raw, _ := json.Marshal(map[string]any{"type": "message_update", "assistantMessageEvent": fields})
		state.Apply(raw)
	}
	arguments := func() string {
		t.Helper()
		require.Thatf(t, len(state.Items) == 1 && state.Items[0].ToolID == "r" && state.Items[0].ToolName == "read", "items: %+v", state.Items)
		return string(state.Items[0].Arguments)
	}
	apply(&state, `{"type":"agent_start"}`)
	event(map[string]any{"type": "toolcall_start", "contentIndex": 0, "id": "r", "toolName": "read"})
	event(map[string]any{"type": "toolcall_delta", "contentIndex": 0, "delta": `{"path":"a`})
	if got := arguments(); got != "null" {
		t.Fatalf("incomplete deltas projected as arguments: %s", got)
	}
	event(map[string]any{"type": "toolcall_delta", "contentIndex": 0, "delta": `.go"}`})
	if got := arguments(); got != `{"path":"a.go"}` {
		t.Fatalf("complete delta-only arguments not projected: %s", got)
	}
	// The same block after a JSON round trip must project identically.
	raw, err := json.Marshal(state.live[0].msg)
	require.NoError(t, err)
	var decoded message
	require.NoError(t, json.Unmarshal(raw, &decoded))
	wire := record{id: state.live[0].id, msg: decoded}
	require.That(t, reflect.DeepEqual(wire.project(), state.live[0].projection), "streamed and wire projections differ")
	event(map[string]any{"type": "toolcall_end", "contentIndex": 0, "toolCall": map[string]any{"type": "toolCall", "id": "r", "name": "read", "arguments": map[string]any{"path": "final.go"}}})
	if got := arguments(); got != `{"path":"final.go"}` {
		t.Fatalf("final arguments are not authoritative: %s", got)
	}

	// Explicit arguments in a snapshot are not replaced by accumulated text,
	// and an explicit null without any delta stays null.
	explicit := record{id: "m", msg: message{Role: "assistant", stream: []content{
		{Type: "toolCall", ID: "x", Name: "read", Arguments: json.RawMessage(`{"path":"explicit.go"}`), Data: `{"path":"delta.go"}`},
		{Type: "toolCall", ID: "y", Name: "read", Arguments: json.RawMessage(`null`)},
	}}}
	p := explicit.project()
	require.Thatf(t, len(p.blocks) == 2 && string(p.blocks[0].item.Arguments) == `{"path":"explicit.go"}` && string(p.blocks[1].item.Arguments) == `null`, "explicit arguments changed: %+v", p.blocks)
}
