package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestTranscriptDisplayBytes(t *testing.T) {
	v := view.Item{ID: "i", Role: "tool", Text: "quoted \""}
	base := len(marshal(v))
	require.That(t, toolDisplayBytes(nil) == 0)
	v.Display = &view.ToolDisplay{Plugin: "a<&>", Blocks: []view.DisplayBlock{{Kind: "text", Text: "界\n\u2028"}}}
	require.That(t, base+toolDisplayBytes(v.Display) == len(marshal(v)), "display field cost differs from wire JSON")
}
