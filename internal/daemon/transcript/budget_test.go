package transcript

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	return data
}

func TestPageBudget(t *testing.T) {
	for _, tc := range []struct{ requested, want int }{
		{-1, 1024}, {0, 65536}, {1, 1024}, {1024, 1024}, {1025, 1025},
		{65537, 65537}, {262144, 262144}, {1 << 30, 262144},
	} {
		require.That(t, PageBudget(tc.requested) == tc.want, tc.requested)
	}
}

func TestFitsItem(t *testing.T) {
	v := view.Item{ID: "i", Role: "user", Text: "<界>"}
	size := len(mustJSON(t, v))
	budget := len(mustJSON(t, []view.Item{v}))
	require.That(t, FitsItem(size, budget) && !FitsItem(size, budget-1))
}

func TestTranscriptDisplayBytes(t *testing.T) {
	v := view.Item{ID: "i", Role: "tool", Text: "quoted \""}
	base := len(mustJSON(t, v))
	require.That(t, DisplayBytes(nil) == 0)
	v.Display = &view.ToolDisplay{Plugin: "a<&>", Blocks: []view.DisplayBlock{{Kind: "text", Text: "界\n\u2028"}}}
	require.That(t, base+DisplayBytes(v.Display) == len(mustJSON(t, v)), "display field cost differs from wire JSON")
}
