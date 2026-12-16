package pirpc

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func TestMultiBackendLegacyPromptWire(t *testing.T) {
	// Compare complete RPC objects. Prompts without attachments must omit
	// images (not encode null), and an omitted behavior keeps legacy steer.
	for _, tc := range []struct {
		v    proto.PromptParams
		want string
	}{
		{proto.PromptParams{Text: "hello"}, `{"type":"prompt","message":"hello","streamingBehavior":"steer"}`},
		{proto.PromptParams{Behavior: "followUp", Images: []view.Image{{MimeType: "image/png", Data: "AQ=="}}}, `{"type":"prompt","message":"","streamingBehavior":"followUp","images":[{"type":"image","data":"AQ==","mimeType":"image/png"}]}`},
	} {
		raw, err := json.Marshal(Prompt(tc.v).payload)
		if err != nil {
			t.Fatal(err)
		}
		var got, want map[string]any
		if err = json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal([]byte(tc.want), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("prompt %s; want %s", raw, tc.want)
		}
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
		{`{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"example"}}`, true, Event{InvalidateHistory: true, AssistantEnded: true, Outcome: "failed", RunFailed: true, ErrorMessage: "example"}},
		{`{"type":"message_end","message":{"role":"assistant","stopReason":"error"}}`, true, Event{InvalidateHistory: true, AssistantEnded: true, Outcome: "failed", RunFailed: true}},
		{`{"type":"message_end","message":{"role":"assistant","stopReason":"aborted"}}`, true, Event{InvalidateHistory: true, AssistantEnded: true, Outcome: "interrupted", RunFailed: true}},
		{`{"type":"message_end","message":{"role":"user","stopReason":"error"}}`, true, Event{InvalidateHistory: true}},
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
