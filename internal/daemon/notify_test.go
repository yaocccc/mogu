package daemon

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/extensions/protocol"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// Known extension facts carry a code and only their own parameters next to
// the unchanged Chinese Message; plain Pi notices carry neither.
func TestNotifyCarriesStructuredKnownFacts(t *testing.T) {
	h := newHandle(&Server{}, "", "/fixture")
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 8)}
	h.subscribeTestPeer(p, proto.SessionRef{})
	next := func(message string) map[string]json.RawMessage {
		raw, _ := json.Marshal(map[string]string{"method": "notify", "message": message, "notifyType": "warning"})
		h.uiRequest(raw, time.Now())
		var f proto.Frame
		err := json.Unmarshal((<-p.out).data, &f)
		require.Thatf(t, err == nil && f.Event == proto.EventSessionNotify, "frame %+v: %v", f, err)
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(f.Data, &fields)
		return fields
	}
	fact, _ := json.Marshal(map[string]any{"name": "filter.redacted", "data": map[string]any{"path": "/a/.env", "message": "secret", "reason": "x"}})
	got := next(protocol.EventPrefix + string(fact))
	var v proto.Notify
	b, _ := json.Marshal(got)
	_ = json.Unmarshal(b, &v)
	require.Thatf(t, v.Message == "已隐藏敏感文件内容：/a/.env" && v.Code == view.NoticeRedacted && v.Params != nil && *v.Params == (view.NoticeParams{Path: "/a/.env"}) && v.Level == "warning", "structured notice: %s", b)
	require.Thatf(t, string(got["params"]) == `{"path":"/a/.env"}`, "params leak other facts: %s", got["params"])
	plain := next("ordinary Pi notice")
	_, ok := plain["code"]
	require.Thatf(t, !ok && plain["params"] == nil && string(plain["message"]) == `"ordinary Pi notice"`, "plain notice changed: %v", plain)
}
