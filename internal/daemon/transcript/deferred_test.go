package transcript

import (
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestDeferredItemExactBudget(t *testing.T) {
	v := view.Item{Source: "src", ID: "i", Role: "tool", ToolID: "<&>", ToolName: "read", Running: true,
		MessageIndex: 2, Display: &view.ToolDisplay{Plugin: "a<&>"}, Text: strings.Repeat("x", 4096)}
	before := string(mustJSON(t, v))
	n := len(before)
	want := v
	want.Text, want.DeferredBytes = "", n
	budget := len(mustJSON(t, want)) + 2
	check := func(budget int) {
		t.Helper()
		got, size := DeferredItem(v, n, budget)
		require.Thatf(t, reflect.DeepEqual(got, want) && size == len(mustJSON(t, want)), "budget %d: got %s (%d bytes)", budget, mustJSON(t, got), size)
	}
	check(budget)
	want.ToolID = ""
	check(budget - 1) // Tool ID must fit whole.
	want.ToolName = ""
	budget = len(mustJSON(t, want)) + 1
	want.Display = nil
	check(budget) // No tool identity without the card.
	require.That(t, string(mustJSON(t, v)) == before, "changed original item")
}
