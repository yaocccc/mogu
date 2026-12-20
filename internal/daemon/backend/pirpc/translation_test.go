package pirpc

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestMultiBackendPromptWire(t *testing.T) {
	// Compare complete RPC objects, including omitted optional fields.
	for _, tc := range []struct {
		text, intent string
		images       []view.Image
		want         string
	}{
		{"hello", "", nil, `{"type":"prompt","message":"hello","streamingBehavior":"steer"}`},
		{"hello", "next", nil, `{"type":"prompt","message":"hello"}`},
		{"", "followUp", []view.Image{{MimeType: "image/png", Data: "AQ=="}}, `{"type":"prompt","message":"","streamingBehavior":"followUp","images":[{"type":"image","data":"AQ==","mimeType":"image/png"}]}`},
	} {
		raw, err := json.Marshal(Prompt(tc.text, tc.images, tc.intent).payload)
		require.NoError(t, err)
		var got, want map[string]any
		require.NoError(t, json.Unmarshal(raw, &got))
		require.NoError(t, json.Unmarshal([]byte(tc.want), &want))
		require.Thatf(t, reflect.DeepEqual(got, want), "prompt %s; want %s", raw, tc.want)
	}
}

func TestMultiBackendLegacyEventClassification(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		valid bool
		want  Event
	}{
		{`{"type":"agent_start"}`, true, Event{InvalidateHistory: true, RunStarted: true, InvalidateStats: true}},
		{`{"type":"agent_settled"}`, true, Event{InvalidateHistory: true, Settled: true, InvalidateStats: true}},
		{`{"type":"turn_end"}`, true, Event{RequestStats: true}},
		{`{"type":"compaction_end"}`, true, Event{InvalidateHistory: true, InvalidateStats: true, RequestStats: true}},
		{`{"type":"extension_ui_request"}`, true, Event{UI: true}},
		{`{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"example"}}`, true, Event{InvalidateHistory: true, AssistantEnded: true, Outcome: "failed", RunFailed: true, ErrorMessage: "Assistant response failed. The reply may be incomplete."}},
		{`{"type":"message_end","message":{"role":"assistant","stopReason":"error"}}`, true, Event{InvalidateHistory: true, AssistantEnded: true, Outcome: "failed", RunFailed: true}},
		{`{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":{"message":"invalid"}}}`, true, Event{InvalidateHistory: true, AssistantEnded: true, Outcome: "failed", RunFailed: true}},
		{`{"type":"message_end","message":{"role":"assistant","stopReason":"aborted"}}`, true, Event{InvalidateHistory: true, AssistantEnded: true, Outcome: "interrupted", RunFailed: true}},
		{`{"type":"message_end","message":{"role":"user","stopReason":"error"}}`, true, Event{InvalidateHistory: true}},
		{`{"type":"message_end","parentToolCallId":"p","message":{"role":"assistant","stopReason":"error"}}`, true, Event{InvalidateHistory: true}},
		{`{"type":"message_end","message":{"role":"assistant","parentToolCallId":"p","stopReason":"aborted"}}`, true, Event{InvalidateHistory: true}},
		{`{"type":"message_end","message":{"role":"assistant","stopReason":"stop"}}`, true, Event{InvalidateHistory: true, AssistantEnded: true, Outcome: "completed"}},
		{`{"type":"future_event"}`, true, Event{}},
		{`{`, false, Event{}},
	} {
		got, ok := DecodeEvent(json.RawMessage(tc.raw))
		if ok != tc.valid || got != tc.want {
			t.Errorf("%s: (%+v,%v); want (%+v,%v)", tc.raw, got, ok, tc.want, tc.valid)
		}
	}
}
