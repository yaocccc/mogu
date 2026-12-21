// Ported from pi-goui internal/extensions/toolrender/cards/codex.go.

// Package cards owns presentation-only labels for optional extensions, never
// execution state.
package cards

// Shared speed multipliers are presentation-only; the route supplies the levels.
var multipliers = map[string]string{"normal": "x1", "fast": "x2.5", "ultrafast": "x8"}

func SpeedMultiplier(mode string) string { return multipliers[mode] }

func SpeedLabel(mode string) string {
	if x := SpeedMultiplier(mode); x != "" {
		return mode + " " + x
	}
	return "normal x1"
}
