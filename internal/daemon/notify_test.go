//go:build linux

package daemon_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestNativePiNotices(t *testing.T) {
	t.Parallel()
	p := piScenarioFixture(t, "Notify", 0)
	p.hold()
	next := func(message, level, marker string) map[string]json.RawMessage {
		t.Helper()
		raw, err := json.Marshal(map[string]string{"type": "extension_ui_request", "method": "notify", "message": message, "notifyType": level})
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
	plain := next("ordinary Pi notice", "warning", "plain")
	require.That(t, string(plain["message"]) == `"ordinary Pi notice"` && string(plain["level"]) == `"warning"`, plain)
	require.That(t, plain["code"] == nil && plain["params"] == nil, plain)
	failure := next("private extension diagnostic", "error", "failure")
	require.That(t, string(failure["message"]) == `"A Pi extension reported an error."` && string(failure["level"]) == `"error"`, failure)
	require.That(t, failure["code"] == nil && failure["params"] == nil, failure)
}
