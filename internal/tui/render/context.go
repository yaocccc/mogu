package render

import (
	"fmt"
	"math"
	"strings"

	"github.com/yaocccc/mogu/internal/proto"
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

// ContextLabel includes the used count even if the backend omits its limit.
func ContextLabel(state proto.SessionMeta) string {
	percent, tokens := contextSummary(state)
	if percent < 0 {
		if n := state.Stats.ContextTokens; n != nil && *n >= 0 {
			return number(*n) + " tokens"
		}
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
