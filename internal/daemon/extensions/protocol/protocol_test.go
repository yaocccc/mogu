package protocol

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/view"
)

func TestUnknownExtensionsKeepStandardFallback(t *testing.T) {
	if Dialog("another-user:form:v9") != "" {
		t.Fatal("unknown dialog must remain a standard Pi dialog")
	}
	if _, recognized := DecodeEvent("ordinary Pi notification"); recognized {
		t.Fatal("ordinary notification must remain visible")
	}
	for _, payload := range []string{`{`, `{"name":"future.event","data":{}}`} {
		event, recognized := DecodeEvent(EventPrefix + payload)
		if !recognized || Notice(event) != "" {
			t.Fatal("unknown or malformed extension facts must not leak protocol text")
		}
	}
}

func TestAdaptersOnlyFormatBusinessFacts(t *testing.T) {
	if Dialog("pi-goui:worker-settings:v1") != WorkerSettings || Dialog("pi-goui:ask-question:v1") != Questionnaire || Dialog("pi-goui:codex-fast:v1") != CodexFastSettings {
		t.Fatal("known dialog routing changed")
	}
	if got := Notice(Event{Name: "worker.settings-saved", Data: json.RawMessage(`{}`)}); got != "Worker 设置已保存，后续任务立即生效" {
		t.Fatalf("unexpected presentation: %q", got)
	}
}

// Structured facts keep the legacy Chinese text and expose only safe params.
func TestStructuredNoticeMatchesLegacyText(t *testing.T) {
	event := Event{Name: "codex.settings-error", Data: json.RawMessage(`{"code":"invalid-level","message":"raw","path":"/x"}`)}
	code, params, ok := Structured(event)
	if !ok || code != "codex.settings-invalid-level" || params != (view.NoticeParams{}) || Notice(event) != "Codex 设置失败：无效的档位" {
		t.Fatalf("invalid level: %q %+v %q", code, params, Notice(event))
	}
	if _, _, ok := Structured(Event{Name: "codex.settings-invalid-level", Data: json.RawMessage(`{}`)}); ok {
		t.Fatal("internal code accepted as an extension event")
	}
	event = Event{Name: "codex.settings-error", Data: json.RawMessage(`{"message":"disk full","level":"fast"}`)}
	if code, params, _ := Structured(event); code != "codex.settings-error" || params != (view.NoticeParams{Message: "disk full"}) || Notice(event) != "保存 Fast 配置失败：disk full" {
		t.Fatalf("error: %q %+v", code, params)
	}
}
