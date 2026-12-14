package render

import (
	"fmt"
	"math"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func contextSummary(state proto.SessionMeta) (float64, string) {
	st := state.Stats
	window := Variant(st.ContextWindow > 0, st.ContextWindow, state.Model.ContextWindow)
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
	if n < 1000 {
		return fmt.Sprint(n)
	}
	value, unit := float64(n)/1000, "K"
	if n >= 1_000_000 {
		value, unit = float64(n)/1_000_000, "M"
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", value), ".0") + unit
}

func compactionStats(m *view.CompactionMetrics) string {
	if m == nil || m.BeforeTokens < 0 || m.AfterTokens < 0 {
		return ""
	}
	text := fmt.Sprintf("≈%s → %s tokens", number(m.BeforeTokens), number(m.AfterTokens))
	if m.BeforeTokens > 0 {
		change := (float64(m.AfterTokens)/float64(m.BeforeTokens) - 1) * 100
		percent := fmt.Sprintf("%+.0f%%", change)
		if change == 0 {
			percent = "0%"
		}
		text += " · " + strings.ReplaceAll(percent, "-", "−")
	}
	return text
}

// systemRows shows a checkpoint synopsis; the full summary unfolds on click.
func systemRows(item view.Item, width int, theme config.Theme, expanded bool, md markdownFunc) []string {
	arrow := ""
	if systemFoldable(item) {
		arrow = Variant(expanded, "⌄", "›") + " "
	}
	rows := []string{paint(fit(arrow+systemSynopsis(item.Text, theme), width), theme.Muted)}
	if stats := compactionStats(item.Compaction); stats != "" {
		// Unlike the synopsis, never clip away the metrics on narrow terminals.
		for line := range strings.SplitSeq(ansi.Wrap(stats, width, ""), "\n") {
			rows = append(rows, paint(line, theme.Text))
		}
	}
	if expanded && systemFoldable(item) {
		rows = append(rows, "")
		rows = append(rows, md(systemSummary(item.Text), width, theme, false).rows...)
	}
	return rows
}

// systemSummary is the summary body without Pi's checkpoint prefix.
func systemSummary(text string) string {
	for _, prefix := range []string{"Context compacted — earlier messages retained", "Branch summary"} {
		if rest, ok := strings.CutPrefix(text, prefix); ok {
			return strings.TrimSpace(rest)
		}
	}
	return strings.TrimSpace(text)
}

func systemFoldable(item view.Item) bool {
	return strings.TrimSpace(Clean(systemSummary(item.Text))) != ""
}
