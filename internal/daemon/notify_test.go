//go:build linux

package daemon_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// Known extension facts carry a code and only their own parameters next to
// the Chinese fallback Message; plain Pi notices carry neither.
func TestNotifyCarriesStructuredKnownFacts(t *testing.T) {
	p := piScenarioFixture(t, "Notify", 0)
	p.hold()
	next := func(message, marker string) map[string]json.RawMessage {
		t.Helper()
		raw, err := json.Marshal(map[string]string{"type": "extension_ui_request", "method": "notify", "message": message, "notifyType": "warning"})
		require.NoError(t, err)
		before := len(p.w.events)
		p.emit(string(raw), `{"type":"fixture_marker","name":"`+marker+`"}`)
		p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool { return s.Meta.Name == marker })
		var fields map[string]json.RawMessage
		for _, f := range p.w.events[before:] {
			if f.Event == proto.EventSessionNotify {
				require.That(t, fields == nil, "duplicate notice")
				require.NoError(t, json.Unmarshal(f.Data, &fields))
			}
		}
		require.That(t, fields != nil, "missing notice")
		return fields
	}
	fact, _ := json.Marshal(map[string]any{"name": "filter.redacted", "data": map[string]any{"path": "/a/.env", "message": "secret", "reason": "x"}})
	got := next(piEventMessage(string(fact)), "structured")
	var v proto.Notify
	b, _ := json.Marshal(got)
	_ = json.Unmarshal(b, &v)
	require.Thatf(t, v.Message == "已隐藏敏感文件内容：/a/.env" && v.Code == view.NoticeRedacted && v.Params != nil && *v.Params == (view.NoticeParams{Path: "/a/.env"}) && v.Level == "warning", "structured notice: %s", b)
	require.Thatf(t, string(got["params"]) == `{"path":"/a/.env"}`, "params leak other facts: %s", got["params"])
	tier := next(piEventMessage(`{"name":"codex.settings-error","data":{"code":"invalid-level","message":"private"}}`), "tier")
	require.That(t, string(tier["code"]) == `"tier.settings-invalid-level"` && string(tier["message"]) == `"档位设置失败：无效的档位"` && string(tier["params"]) == "{}", tier)
	plain := next("ordinary Pi notice", "plain")
	_, ok := plain["code"]
	require.Thatf(t, !ok && plain["params"] == nil && string(plain["message"]) == `"ordinary Pi notice"`, "plain notice changed: %v", plain)
}
