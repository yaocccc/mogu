package session

import (
	"encoding/json"
	"github.com/yaocccc/mogu/internal/daemon/extensions/sessionview"
	"github.com/yaocccc/mogu/internal/require"
	"testing"
)

func TestCompactionMetricsLiveAndHistory(t *testing.T) {
	compact := `{"type":"compaction","id":"c","parentId":null,"summary":"# Summary\nKeep working"}`
	metrics := `{"type":"custom","id":"m","parentId":"c","customType":"sol-pi-online-context-metrics-v1","data":{"version":1,"compactionId":"c","estimated":true,"beforeTokens":80000,"afterTokens":24000}}`
	var live State
	live.SetExtensionProjection(&sessionview.State{})
	require.NoError(t, live.LoadEntries(json.RawMessage(`{"entries":[`+compact+`],"leafId":"c"}`)))
	require.That(t, len(live.Items) == 1 && live.Items[0].Compaction == nil, "old checkpoints must not invent metrics")
	require.That(t, live.Apply(json.RawMessage(`{"type":"entry_appended","entry":`+metrics+`}`)), "metrics append must refresh history")
	var restored State
	restored.SetExtensionProjection(&sessionview.State{})
	for _, s := range []*State{&live, &restored} {
		require.NoError(t, s.LoadEntries(json.RawMessage(`{"entries":[`+compact+`,`+metrics+`],"leafId":"m"}`)))
		if len(s.Items) != 1 || s.MessageCount != 1 {
			t.Fatalf("display-only metadata added transcript records: %#v", s.Items)
		}
		m := s.Items[0].Compaction
		require.Thatf(t, m != nil && m.BeforeTokens == 80000 && m.AfterTokens == 24000, "missing checkpoint metrics: %#v", m)
		// Metadata on another branch must not leak into an older checkpoint.
		require.NoError(t, s.LoadEntries(json.RawMessage(`{"entries":[`+compact+`,`+metrics+`],"leafId":"c"}`)))
		require.That(t, s.Items[0].Compaction == nil, "off-branch metrics leaked")
	}
}
