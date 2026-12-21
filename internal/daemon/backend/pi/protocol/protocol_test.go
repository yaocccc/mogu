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

// Tier settings use native event names but expose only neutral codes and safe params.
func TestStructuredTierNotice(t *testing.T) {
	event := Event{Name: "codex.settings-error", Data: json.RawMessage(`{"code":"invalid-level","message":"raw","path":"/x"}`)}
	code, params, ok := Structured(event)
	if !ok || code != "tier.settings-invalid-level" || params != (view.NoticeParams{}) || Notice(event) != "档位设置失败：无效的档位" {
		t.Fatalf("invalid level: %q %+v %q", code, params, Notice(event))
	}
	for _, name := range []string{"codex.settings-invalid-level", "tier.settings-invalid-level", "tier.settings-error", "tier.settings-saved"} {
		_, _, ok = Structured(Event{Name: name, Data: json.RawMessage(`{}`)})
		require.That(t, !ok, "internal code accepted as an extension event", name)
	}
	event = Event{Name: "codex.settings-saved", Data: json.RawMessage(`{"level":"fast","message":"private"}`)}
	code, params, ok = Structured(event)
	require.That(t, ok && code == "tier.settings-saved" && params == (view.NoticeParams{Level: "fast"}) && Notice(event) == "档位已设为 fast", code, params)
	event = Event{Name: "codex.settings-error", Data: json.RawMessage(`{"message":"disk full","level":"fast"}`)}
	code, params, ok = Structured(event)
	require.Thatf(t, ok && code == "tier.settings-error" && params == (view.NoticeParams{Message: "disk full"}) && Notice(event) == "保存档位设置失败：disk full", "error: %q %+v", code, params)
}
