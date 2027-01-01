package transcript

import (
	"encoding/json"

	"github.com/yaocccc/mogu/internal/view"
)

// Only the JSON items array counts towards the budget, not metadata or the envelope.
const (
	MinPageBytes     = 1 << 10
	DefaultPageBytes = 64 << 10
	MaxPageBytes     = 256 << 10
)

// PageBudget selects the default for zero and clamps explicit requests.
func PageBudget(n int) int {
	if n == 0 {
		return DefaultPageBytes
	}
	return max(MinPageBytes, min(n, MaxPageBytes))
}

// FitsItem reserves the array brackets even when the item is alone.
func FitsItem(size, budget int) bool {
	return size+2 <= budget
}

// DisplayBytes is the cost of adding the optional display field to an item.
func DisplayBytes(d *view.ToolDisplay) int {
	if d == nil {
		return 0
	}
	return len(`,"display":`) + jsonBytes(d)
}

// Match the wire encoding, including HTML escaping and zero bytes on error.
func jsonBytes(v any) int {
	data, _ := json.Marshal(v)
	return len(data)
}
