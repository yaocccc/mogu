package session

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestCustomCheckpointCannotInjectState(t *testing.T) {
	t.Parallel()
	const compact = `{"type":"compaction","id":"c","parentId":null,"summary":"Summary"}`
	const private = `{"type":"custom","id":"m","parentId":"c","customType":"example.metrics","data":{"version":1,"compactionId":"c","estimated":true,"beforeTokens":40,"afterTokens":20,"message":{"role":"user","content":"private"}}}`
	var s State
	require.NoError(t, s.LoadEntries(json.RawMessage(`{"entries":[`+compact+`,`+private+`],"leafId":"m"}`)))
	require.That(t, len(s.Items) == 1 && s.MessageCount == 1 && s.Items[0].Compaction == nil && s.Items[0].Text == "Context compacted — earlier messages retained\nSummary", "custom data changed transcript", s.Items)
}

func TestCustomMessageVisibilityDoesNotPoisonRecordCache(t *testing.T) {
	t.Parallel()
	var s State
	for _, display := range []string{"true", "false", "true"} {
		raw := json.RawMessage(`{"entries":[{"type":"message","id":"m","parentId":null,"message":{"role":"custom","customType":"example","display":` + display + `,"content":[{"type":"text","text":"background"}]}},{"type":"message","id":"a","parentId":"m","message":{"role":"assistant","content":[{"type":"text","text":"visible"}]}}],"leafId":"a"}`)
		require.NoError(t, s.LoadEntries(raw))
		if display == "false" {
			require.That(t, len(s.Items) == 1 && s.Items[0].Text == "visible" && s.MessageCount == 1, "hidden custom message leaked", s.Items)
		} else {
			require.That(t, len(s.Items) == 2 && s.Items[0].Text == "background" && s.Items[1].MessageIndex == 2 && s.MessageCount == 2, "visible custom message missing", s.Items)
		}
	}
}
