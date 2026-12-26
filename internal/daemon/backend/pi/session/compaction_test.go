package session

import (
	"encoding/json"
	"github.com/yaocccc/mogu/internal/require"
	"testing"
)

func TestNativeCompactionIgnoresCustomMetrics(t *testing.T) {
	t.Parallel()
	compact := `{"type":"compaction","id":"c","parentId":null,"summary":"# Summary\nKeep working"}`
	metrics := `{"type":"custom","id":"m","parentId":"c","customType":"example.metrics","data":{"version":1,"compactionId":"c","estimated":true,"beforeTokens":80000,"afterTokens":24000}}`
	var live State
	require.NoError(t, live.LoadEntries(json.RawMessage(`{"entries":[`+compact+`],"leafId":"c"}`)))
	require.That(t, len(live.Items) == 1 && live.Items[0].Compaction == nil, "old checkpoints must not invent metrics")
	require.That(t, live.Apply(json.RawMessage(`{"type":"entry_appended","entry":`+metrics+`}`)), "metrics append must refresh history")
	var restored State
	for _, s := range []*State{&live, &restored} {
		require.NoError(t, s.LoadEntries(json.RawMessage(`{"entries":[`+compact+`,`+metrics+`],"leafId":"m"}`)))
		require.Thatf(t, len(s.Items) == 1 && s.MessageCount == 1, "display-only metadata added transcript records: %#v", s.Items)
		require.Thatf(t, s.Items[0].Compaction == nil && s.Items[0].Text == "Context compacted — earlier messages retained\n# Summary\nKeep working", "private entry altered checkpoint: %#v", s.Items[0])
		// Metadata on another branch must not leak into an older checkpoint.
		require.NoError(t, s.LoadEntries(json.RawMessage(`{"entries":[`+compact+`,`+metrics+`],"leafId":"c"}`)))
		require.That(t, s.Items[0].Compaction == nil, "off-branch metrics leaked")
	}
}
