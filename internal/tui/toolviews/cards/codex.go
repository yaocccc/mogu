// Ported from pi-goui internal/extensions/toolrender/cards/codex.go.

// Package cards owns presentation-only labels for optional extensions, never
// execution state.
package cards

// CodexMultiplier is presentation-only; persisted mode values remain unchanged.
var multipliers = map[string]string{"normal": "x1", "fast": "x2.5", "ultrafast": "x8"}

func CodexMultiplier(mode string) string { return multipliers[mode] }

func CodexModeLabel(mode string) string {
	if x := CodexMultiplier(mode); x != "" {
		return mode + " " + x
	}
	return "normal x1"
}
