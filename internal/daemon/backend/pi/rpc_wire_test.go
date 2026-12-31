package pi

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestClearedDraft(t *testing.T) {
	raw := []byte(`{"steering":["one","two"],"followUp":["three"]}`)
	exclude := map[string]bool{"report": true}
	draft, err := clearedDraft(raw, []string{"report", ""}, exclude)
	require.NoError(t, err)
	require.That(t, draft == "two\n\nthree", draft)
	// Changed queue shape: the old slot IDs no longer identify the cleared rows.
	draft, err = clearedDraft(raw, []string{"report"}, exclude)
	require.NoError(t, err)
	require.That(t, draft == "one\n\ntwo\n\nthree", draft)
	for _, raw := range []string{
		`{"steering":["one"]}`,
		`{"steering":["one"],"followUp":null}`,
		`{"steering":["one"],"followUp":[],"steering":[]}`,
	} {
		draft, err := clearedDraft([]byte(raw), nil, nil)
		require.That(t, err == driver.ErrDeliveryUnknown && draft == "", raw, draft, err)
	}
}

func TestCanClearPending(t *testing.T) {
	state := func(raw string) session.NativeActivity {
		t.Helper()
		var a session.NativeActivity
		require.NoError(t, json.Unmarshal([]byte(raw), &a))
		return a
	}
	allowed := map[string]bool{"s1": true, "s2": true}
	for _, tc := range []struct {
		name     string
		state    string
		steering []string
		followUp int
		allowed  map[string]bool
		want     bool
	}{
		{"single-allowed", `{"isStreaming":false,"isCompacting":false,"pendingMessageCount":1}`, []string{"s1"}, 0, allowed, true},
		{"multiple-allowed", `{"isStreaming":false,"isCompacting":false,"pendingMessageCount":2,"steering":["a","b"],"followUp":[]}`, []string{"s1", "s2"}, 0, allowed, true},
		{"empty-allowed", `{"isStreaming":false,"isCompacting":false,"pendingMessageCount":1}`, []string{"s1"}, 0, nil, false},
		{"empty-slots", `{"isStreaming":false,"isCompacting":false,"pendingMessageCount":1}`, nil, 0, allowed, false},
		{"anonymous-slot", `{"isStreaming":false,"isCompacting":false,"pendingMessageCount":2}`, []string{"s1", ""}, 0, allowed, false},
		{"user-slot", `{"isStreaming":false,"isCompacting":false,"pendingMessageCount":2}`, []string{"s1", "user"}, 0, allowed, false},
		{"event-followup", `{"isStreaming":false,"isCompacting":false,"pendingMessageCount":1}`, []string{"s1"}, 1, allowed, false},
		{"state-followup", `{"isStreaming":false,"isCompacting":false,"pendingMessageCount":1,"followUp":["later"]}`, []string{"s1"}, 0, allowed, false},
		{"pending-count-mismatch", `{"isStreaming":false,"isCompacting":false,"pendingMessageCount":2}`, []string{"s1"}, 0, allowed, false},
		{"state-steering-mismatch", `{"isStreaming":false,"isCompacting":false,"pendingMessageCount":1,"steering":["a","b"]}`, []string{"s1"}, 0, allowed, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := canClearPending(state(tc.state), readActivity{steering: tc.steering, followUp: tc.followUp}, tc.allowed)
			require.That(t, got == tc.want, tc.name, got, tc.want)
		})
	}
}

func TestUnexpectedOrConflictingDisposition(t *testing.T) {
	for _, raw := range []string{
		`{"disposition":"queued"}`,
		`{"disposition":"queued","disposition":"handled"}`,
		`{"disposition":"started","Disposition":"queued"}`,
	} {
		if r := rpcPromptReceipt([]byte(raw), "raw-id", false); r.State != driver.Unknown || r.AckID != "raw-id" {
			t.Errorf("ambiguous receipt %+v", r)
		}
	}
}

func TestPiSteerDispositions(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		state driver.Delivery
		want  driver.Disposition
	}{
		{`{"disposition":"queued"}`, driver.Accepted, driver.Handled},
		{`{"disposition":"handled"}`, driver.Accepted, driver.Handled},
		{`{"disposition":"started"}`, driver.Accepted, driver.Started},
		{`{"disposition":"queued","Disposition":"started"}`, driver.Unknown, ""},
		{`{"disposition":"future"}`, driver.Unknown, ""},
		{`{}`, driver.Unknown, ""},
	} {
		r := rpcPromptReceipt([]byte(tc.raw), "native-id", true)
		require.That(t, r.State == tc.state && r.Disposition == tc.want && r.AckID == "native-id" && r.TurnID == "", tc.raw, r)
	}
}

func TestMultiBackendPromptWire(t *testing.T) {
	// Compare complete RPC objects, including omitted optional fields.
	for _, tc := range []struct {
		text   string
		images []view.Image
		want   string
	}{
		{"hello", nil, `{"type":"prompt","message":"hello"}`},
		{"", []view.Image{{MimeType: "image/png", Data: "AQ=="}}, `{"type":"prompt","message":"","images":[{"type":"image","data":"AQ==","mimeType":"image/png"}]}`},
	} {
		raw, err := json.Marshal(rpcPrompt(tc.text, tc.images, false).payload)
		require.NoError(t, err)
		var got, want map[string]any
		require.NoError(t, json.Unmarshal(raw, &got))
		require.NoError(t, json.Unmarshal([]byte(tc.want), &want))
		require.Thatf(t, reflect.DeepEqual(got, want), "prompt %s; want %s", raw, tc.want)
	}
}

func TestAssistantFailureNotification(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"Codex error: This content was flagged for possible cybersecurity risk. private", "The model provider blocked this request for possible cybersecurity risk. If you think this was a mistake, contact the provider."},
		{"You have hit your ChatGPT usage limit (private plan).", "You have reached the model provider's usage limit."},
		{"Your input exceeds the context window of this model. private", "The input exceeds the model's context window."},
		{"Request timed out.", "The request to the model provider timed out."},
		{"Codex SSE response headers timed out after 60000ms", "The request to the model provider timed out."},
		{"private: This content was flagged for possible cybersecurity risk.", "Assistant response failed. The reply may be incomplete."},
	} {
		raw := `{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"` + tc.body + `"}}`
		got, ok := DecodeEvent(json.RawMessage(raw))
		if !ok || !got.RunFailed || got.ErrorMessage != tc.want {
			t.Errorf("%q: got %+v, want failure with %q", tc.body, got, tc.want)
		}
	}
}

func TestMultiBackendLegacyEventClassification(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		valid bool
		want  RPCEvent
	}{
		{`{"type":"agent_start"}`, true, RPCEvent{RunStarted: true, InvalidateStats: true}},
		{`{"type":"agent_settled"}`, true, RPCEvent{Settled: true, InvalidateStats: true}},
		{`{"type":"turn_end"}`, true, RPCEvent{RequestStats: true}},
		{`{"type":"compaction_end"}`, true, RPCEvent{InvalidateStats: true, RequestStats: true}},
		{`{"type":"extension_ui_request"}`, true, RPCEvent{UI: true}},
		{`{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"example"}}`, true, RPCEvent{AssistantEnded: true, Outcome: "failed", RunFailed: true, ErrorMessage: "Assistant response failed. The reply may be incomplete."}},
		{`{"type":"message_end","message":{"role":"assistant","stopReason":"error"}}`, true, RPCEvent{AssistantEnded: true, Outcome: "failed", RunFailed: true}},
		{`{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":{"message":"invalid"}}}`, true, RPCEvent{AssistantEnded: true, Outcome: "failed", RunFailed: true}},
		{`{"type":"message_end","message":{"role":"assistant","stopReason":"aborted"}}`, true, RPCEvent{AssistantEnded: true, Outcome: "interrupted", RunFailed: true}},
		{`{"type":"message_end","message":{"role":"user","stopReason":"error"}}`, true, RPCEvent{}},
		{`{"type":"message_end","parentToolCallId":"p","message":{"role":"assistant","stopReason":"error"}}`, true, RPCEvent{}},
		{`{"type":"message_end","message":{"role":"assistant","parentToolCallId":"p","stopReason":"aborted"}}`, true, RPCEvent{}},
		{`{"type":"message_end","message":{"role":"assistant","stopReason":"stop"}}`, true, RPCEvent{AssistantEnded: true, Outcome: "completed"}},
		{`{"type":"future_event"}`, true, RPCEvent{}},
		{`{`, false, RPCEvent{}},
	} {
		got, ok := DecodeEvent(json.RawMessage(tc.raw))
		if ok != tc.valid || got != tc.want {
			t.Errorf("%s: (%+v,%v); want (%+v,%v)", tc.raw, got, ok, tc.want, tc.valid)
		}
	}
}
