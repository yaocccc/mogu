package render

import (
	"fmt"
	"github.com/yaocccc/mogu/internal/proto"
	"math"
	"strings"
)

func contextSummary(state proto.SessionMeta) (float64, string) {
	st := state.Stats
	window := st.ContextWindow
	if window <= 0 {
		window = state.Model.ContextWindow
	}
	percent := -1.0
	if st.ContextPercent != nil {
		percent = *st.ContextPercent
	} else if st.ContextTokens != nil && *st.ContextTokens >= 0 && window > 0 {
		percent = float64(*st.ContextTokens) * 100 / float64(window)
	}
	if math.IsNaN(percent) || math.IsInf(percent, 0) || percent < 0 {
		percent = -1
	}
	used, total := "—", "—"
	if st.ContextTokens != nil && *st.ContextTokens >= 0 {
		used = number(*st.ContextTokens)
	}
	if window > 0 {
		total = number(window)
	}
	return percent, used + "/" + total
}

// ContextLabel is the context-window usage, e.g. "12.3% 132K/1M". It is empty
// unless the percentage is known; unknown token counts are left out rather
// than shown as placeholders.
func ContextLabel(state proto.SessionMeta) string {
	percent, tokens := contextSummary(state)
	if percent < 0 {
		return ""
	}
	label := fmt.Sprintf("%.1f%%", percent)
	if !strings.Contains(tokens, "—") {
		label += " " + tokens
	}
	return label
}

func number(n int) string {
	unit := ""
	value := float64(n)
	if n >= 1_000_000 {
		value /= 1_000_000
		unit = "M"
	} else if n >= 1000 {
		value /= 1000
		unit = "K"
	}
	if unit == "" {
		return fmt.Sprint(n)
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", value), ".0") + unit
}
