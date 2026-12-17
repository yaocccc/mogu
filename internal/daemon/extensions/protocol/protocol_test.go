package protocol

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestUnknownExtensionsKeepStandardFallback(t *testing.T) {
	_, recognized := DecodeEvent("ordinary Pi notification")
	require.That(t, !recognized, "ordinary notification must remain visible")
	for _, payload := range []string{`{`, `{"name":"future.event","data":{}}`} {
		event, recognized := DecodeEvent(EventPrefix + payload)
		require.That(t, recognized && Notice(event) == "", "unknown or malformed extension facts must not leak protocol text")
	}
}

func TestAdaptersOnlyFormatBusinessFacts(t *testing.T) {
	got := Notice(Event{Name: "worker.settings-saved", Data: json.RawMessage(`{}`)})
	require.Thatf(t, got == "Worker 设置已保存，后续任务立即生效", "unexpected presentation: %q", got)
}

// Structured facts keep the legacy Chinese text and expose only safe params.
func TestStructuredNoticeMatchesLegacyText(t *testing.T) {
	event := Event{Name: "codex.settings-error", Data: json.RawMessage(`{"code":"invalid-level","message":"raw","path":"/x"}`)}
	code, params, ok := Structured(event)
	if !ok || code != "codex.settings-invalid-level" || params != (view.NoticeParams{}) || Notice(event) != "Codex 设置失败：无效的档位" {
		t.Fatalf("invalid level: %q %+v %q", code, params, Notice(event))
	}
	_, _, ok = Structured(Event{Name: "codex.settings-invalid-level", Data: json.RawMessage(`{}`)})
	require.That(t, !ok, "internal code accepted as an extension event")
	event = Event{Name: "codex.settings-error", Data: json.RawMessage(`{"message":"disk full","level":"fast"}`)}
	code, params, _ = Structured(event)
	require.Thatf(t, code == "codex.settings-error" && params == (view.NoticeParams{Message: "disk full"}) && Notice(event) == "保存 Fast 配置失败：disk full", "error: %q %+v", code, params)
}
