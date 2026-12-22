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

// ContextLabel includes the used count even if the backend omits its limit.
func ContextLabel(state proto.SessionMeta) string {
	_, label, detail := ContextParts(state)
	return strings.TrimSpace(label + " " + detail)
}

// ContextParts keeps the raw percentage (-1 if unknown) separate from the
// rounded label and optional token counts for responsive, styled displays.
func ContextParts(state proto.SessionMeta) (percent float64, label, detail string) {
	st := state.Stats
	window := Variant(st.ContextWindow > 0, st.ContextWindow, state.Model.ContextWindow)
	known := st.ContextTokens != nil && *st.ContextTokens >= 0
	percent = -1.0
	if st.ContextPercent != nil {
		percent = *st.ContextPercent
	} else if known && window > 0 {
		percent = float64(*st.ContextTokens) * 100 / float64(window)
	}
	if math.IsNaN(percent) || math.IsInf(percent, 0) || percent < 0 {
		if known {
			return -1, "", number(*st.ContextTokens) + " tokens"
		}
		return -1, "", ""
	}
	if known && window > 0 {
		detail = number(*st.ContextTokens) + "/" + number(window)
	}
	return percent, fmt.Sprintf("%.1f%%", percent), detail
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

// systemHeading includes the checkpoint synopsis and any token counts.
func systemHeading(item view.Item, width int, theme config.Theme, expanded bool) []string {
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
	return rows
}

var systemPrefixes = [...]struct{ prefix, en, zh string }{
	{"Context compacted — earlier messages retained", "Context compacted", "上下文已压缩"},
	{"Branch summary", "Branch summary", "分支摘要"},
}

func systemSynopsis(text string, theme config.Theme) string {
	text = Clean(text)
	for _, p := range systemPrefixes {
		if rest, ok := strings.CutPrefix(text, p.prefix); ok {
			// The prefixes are session data; only the label is UI copy.
			label := tr(theme, p.en, p.zh)
			// Skip Markdown-only headings rather than spend the row on 'Summary'.
			for line := range strings.SplitSeq(strings.TrimSpace(rest), "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "#") || line == "" {
					continue
				}
				return label + " · " + oneLine(line)
			}
			return label
		}
	}
	return oneLine(text)
}

// systemSummary is the summary body without the checkpoint prefix.
func systemSummary(text string) string {
	for _, p := range systemPrefixes {
		if rest, ok := strings.CutPrefix(text, p.prefix); ok {
			return strings.TrimSpace(rest)
		}
	}
	return strings.TrimSpace(text)
}

func systemFoldable(item view.Item) bool {
	return strings.TrimSpace(Clean(systemSummary(item.Text))) != ""
}
