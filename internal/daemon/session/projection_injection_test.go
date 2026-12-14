package session

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/extensions/sessionview"
	"github.com/yaocccc/mogu/internal/require"
)

func TestSessionProjectionIsOptionalAndInstanceScoped(t *testing.T) {
	const compact = `{"type":"compaction","id":"c","parentId":null,"summary":"Summary"}`
	const metric = `{"type":"custom","id":"m","parentId":"c","customType":"sol-pi-online-context-metrics-v1","data":{"version":1,"compactionId":"c","estimated":true,"beforeTokens":40,"afterTokens":20}}`
	var enabled, other, native State
	enabled.SetExtensionProjection(&sessionview.State{})
	other.SetExtensionProjection(&sessionview.State{})
	history := json.RawMessage(`{"entries":[` + compact + `,` + metric + `],"leafId":"m"}`)
	require.NoError(t, enabled.LoadEntries(history))
	require.NoError(t, native.LoadEntries(history))
	require.NoError(t, other.LoadEntries(json.RawMessage(`{"entries":[`+compact+`],"leafId":"c"}`)))
	for _, s := range []*State{&enabled, &other, &native} {
		require.That(t, len(s.Items) == 1 && s.MessageCount == 1, "optional projection altered the transcript")
	}
	if enabled.Items[0].Compaction == nil || native.Items[0].Compaction != nil || other.Items[0].Compaction != nil {
		t.Fatal("compaction metrics leaked to another session or a disabled projector")
	}
}

func TestSessionProjectionVisibilityDoesNotPoisonRecordCache(t *testing.T) {
	raw := json.RawMessage(`{"messages":[{"role":"custom","customType":"web-search-content-ready","content":[{"type":"text","text":"background"}]},{"role":"assistant","content":[{"type":"text","text":"visible"}]}]}`)
	var s State
	require.NoError(t, s.LoadMessages(raw))
	require.Thatf(t, len(s.Items) == 2 && s.MessageCount == 2, "native fallback lost records: %+v", s.Items)
	s.SetExtensionProjection(&sessionview.State{})
	if len(s.Items) != 1 || s.Items[0].Text != "visible" || s.Items[0].MessageIndex != 2 || s.MessageCount != 2 {
		t.Fatalf("hidden record changed ordinals: %+v", s.Items)
	}
	s.SetExtensionProjection(nil)
	if len(s.Items) != 2 || s.Items[0].Text != "background" || s.Items[1].MessageIndex != 2 || s.MessageCount != 2 {
		t.Fatalf("detaching projection lost cached native output: %+v", s.Items)
	}
}
