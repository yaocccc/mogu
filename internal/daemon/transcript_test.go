package daemon

import (
	"reflect"
	"strings"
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

func TestDeferredItemExactBudget(t *testing.T) {
	v := view.Item{Source: "src", ID: "i", Role: "tool", ToolID: "<&>", ToolName: "read", Running: true,
		MessageIndex: 2, Display: &view.ToolDisplay{Plugin: "a<&>"}, Text: strings.Repeat("x", 4096)}
	n := len(marshal(v))
	want := v
	want.Text, want.DeferredBytes = "", n
	budget := len(marshal(want)) + 2
	require.That(t, reflect.DeepEqual(deferredItem(v, n, budget), want))
	want.ToolID = ""
	require.That(t, reflect.DeepEqual(deferredItem(v, n, budget-1), want), "tool ID must fit whole")
	want.ToolName = ""
	budget = len(marshal(want)) + 1
	want.Display = nil
	require.That(t, reflect.DeepEqual(deferredItem(v, n, budget), want), "identity without card")
}
