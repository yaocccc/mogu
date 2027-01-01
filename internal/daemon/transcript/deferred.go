package transcript

import "github.com/yaocccc/mogu/internal/view"

// DeferredItem returns a marker and its encoded size. Even when its identity
// cannot fit, the original is addressable by absolute index and revision.
func DeferredItem(item view.Item, fullBytes, budget int) (view.Item, int) {
	v := view.Item{
		Source: item.Source, DeferredBytes: fullBytes, ID: item.ID, Role: item.Role,
		MessageIndex: item.MessageIndex, Running: item.Running, HasResult: item.HasResult, Error: item.Error,
	}
	if len(v.Role) > 64 {
		v.Role = ""
	}
	if len(v.ID) > budget || !FitsItem(jsonBytes(v), budget) {
		v.ID = ""
	}
	v.Display = item.Display
	if v.Display != nil && !FitsItem(jsonBytes(v), budget) {
		v.Display = nil
	}
	if v.Display != nil {
		// Clients open tasks and title the card by tool identity. Add each whole
		// identifier only if it fits; never truncate or derive one.
		for _, f := range []struct {
			dst *string
			src string
		}{{&v.ToolName, item.ToolName}, {&v.ToolID, item.ToolID}} {
			if len(f.src) > budget {
				continue
			}
			*f.dst = f.src
			if !FitsItem(jsonBytes(v), budget) {
				*f.dst = ""
			}
		}
	}
	return v, jsonBytes(v)
}
