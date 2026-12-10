package render

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
)

// Ported from pi-goui internal/core/render/dashboard_quota.go: the sidebar's
// plan-usage row (PlanUsageLine), its hover detail (PlanUsageFrame) and the
// dashboard widget body (planUsageRows), shared by both.

// PlanQuota contains presentation data only. The caller supplies Now (the
// daemon's clock); rendering never reads the clock, credentials or network.
type PlanQuota struct {
	Label            string
	Short            string  // Compact name for the sidebar status line; derived when empty.
	RemainingPercent float64 // Known, finite shares only.
	ResetAt          time.Time
	Credits          *float64
	UnlimitedCredits bool
	Now              time.Time
}

// quotaAlert is the color for a plan that is running out: the warning color at
// 25% remaining or less, the error color at 10% or less. Otherwise it is empty.
func quotaAlert(value float64, t config.Theme) string {
	switch {
	case value <= 10:
		return t.Error
	case value <= 25:
		return t.Warning
	}
	return ""
}

// PlanUsageLine is the sidebar summary: remaining percentages only, joined
// by dim separators ("12% | 42% | 12%"). When they do not all fit, the
// leading whole percentages are kept and " | …" marks the rest (only the
// first share alone may appear without the mark when nothing more fits). Percentages
// keep their alert colors and are never cut; it returns "" when not even one
// fits. The caller aligns it.
func PlanUsageLine(quotas []PlanQuota, width int, t config.Theme) string {
	if width <= 0 || len(quotas) == 0 {
		return ""
	}
	dim := t.Dim
	if dim == "" {
		dim = t.Muted
	}
	sep := paint(" | ", dim)
	shares := make([]string, len(quotas))
	for i := range quotas {
		color := t.Text
		if alert := quotaAlert(quotas[i].RemainingPercent, t); alert != "" {
			color = alert
		}
		shares[i] = paint(quotaPercent(quotas[i].RemainingPercent), color)
	}
	if s := strings.Join(shares, sep); ansi.StringWidth(s) <= width {
		return s
	}
	// Hidden shares are always marked, except when only the first one fits.
	for n := len(shares) - 1; n > 0; n-- {
		if s := strings.Join(shares[:n], sep) + sep + paint("…", dim); ansi.StringWidth(s) <= width {
			return s
		}
	}
	if ansi.StringWidth(shares[0]) <= width {
		return shares[0]
	}
	return ""
}

// planUsageMinWidth is the width of the "12% | 42% | 12%" summary.
func planUsageMinWidth(quotas []PlanQuota) int {
	if len(quotas) == 0 {
		return 0
	}
	w := 3 * (len(quotas) - 1)
	for i := range quotas {
		w += ansi.StringWidth(quotaPercent(quotas[i].RemainingPercent))
	}
	return w
}

// PlanUsageFrame is the framed detail shown for the sidebar summary: a title
// and one row per plan at exactly the given outer width.
func PlanUsageFrame(quotas []PlanQuota, width int, t config.Theme) []string {
	width = max(5, width)
	inner := width - 4
	content := []string{"\x1b[1m" + paint(fit("󰑐 "+tr(t, "PLAN USAGE", "套餐用量"), inner), t.Text) + "\x1b[22m", ""}
	content = append(content, planUsageRows(quotas, inner, t)...)
	rows := []string{"╭" + strings.Repeat("─", width-2) + "╮"}
	for _, line := range content {
		line = fit(line, inner)
		rows = append(rows, "│ "+line+strings.Repeat(" ", inner-ansi.StringWidth(line))+" │")
	}
	rows = append(rows, "╰"+strings.Repeat("─", width-2)+"╯")
	return frames.Gradient("sidebar", rows, width, t)
}

// planUsageRows lists each signed-in subscription as name, rail, remaining
// share and time to reset, in columns shared by every row (pi-goui's
// dashboard quotaWidget body).
func planUsageRows(quotas []PlanQuota, w int, t config.Theme) []string {
	w = max(1, w)
	if len(quotas) == 0 {
		return widgetLines(tr(t, "No plan usage available", "暂无套餐用量数据"), w, t.Muted)
	}
	type row struct{ label, share, reset string }
	items := make([]row, len(quotas))
	labelWidth, shareWidth, resetWidth := 0, 0, 0
	for i := range quotas {
		q := &quotas[i]
		items[i] = row{oneLine(q.Label), quotaPercent(q.RemainingPercent), quotaCountdown(q)}
		labelWidth = max(labelWidth, ansi.StringWidth(items[i].label))
		shareWidth = max(shareWidth, ansi.StringWidth(items[i].share))
		resetWidth = max(resetWidth, ansi.StringWidth(items[i].reset))
	}
	// Long names give way to the rail, but keep at least eight cells.
	fixed := shareWidth + 2 // gutters: one after the name and one after the rail
	if resetWidth > 0 {
		fixed += resetWidth + 2 // two before the reset
	}
	labelWidth = min(labelWidth, max(min(labelWidth, 8), w-fixed-8))
	cells := w - labelWidth - fixed
	var rows []string
	for i, item := range items {
		value := quotas[i].RemainingPercent
		accent, shareColor := t.Accent, t.Text
		if alert := quotaAlert(value, t); alert != "" {
			accent, shareColor = alert, alert
		}
		if cells < 3 { // No room for a rail: keep the name and both values.
			rows = append(rows, tokenRow(item.label, strings.TrimSpace(item.share+" "+item.reset), w, t)...)
			continue
		}
		label := ansi.Truncate(item.label, labelWidth, "…")
		filled := 0
		if value > 0 {
			filled = min(cells, max(1, int(math.Round(float64(cells)*min(100.0, value)/100))))
		}
		reset := ""
		if resetWidth > 0 {
			reset = strings.Repeat(" ", resetWidth-ansi.StringWidth(item.reset)+2) + paint(item.reset, t.Muted)
		}
		rows = append(rows, paint(label, t.Text)+strings.Repeat(" ", labelWidth-ansi.StringWidth(label)+1)+
			paint(strings.Repeat("━", filled), accent)+paint(strings.Repeat("─", cells-filled), t.Border)+
			strings.Repeat(" ", shareWidth-ansi.StringWidth(item.share)+1)+paint(item.share, shareColor)+reset)
	}
	return rows
}

func quotaPercent(value float64) string {
	return fmt.Sprintf("%.0f%%", min(100.0, max(0.0, value)))
}

// quotaCountdown is the time to reset, or empty when it is unknown.
func quotaCountdown(q *PlanQuota) string {
	if q.ResetAt.IsZero() || q.Now.IsZero() {
		return ""
	}
	minutes := int64(math.Ceil(q.ResetAt.Sub(q.Now).Minutes()))
	if minutes < 0 {
		minutes = 0
	}
	days, hours := minutes/1440, (minutes%1440)/60
	if days > 0 {
		return fmt.Sprintf("%dd%dh", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh%dm", hours, minutes%60)
	}
	return fmt.Sprintf("%dm", minutes)
}

// Wrap labels rather than dropping their values on small terminals. Only a
// grapheme wider than the entire column needs to be replaced by an ellipsis.
func widgetLines(s string, width int, color string) []string {
	raw := lines(ansi.Wrap(oneLine(s), width, ""))
	for i, line := range raw {
		raw[i] = paint(fit(line, width), color)
	}
	return raw
}

func tokenRow(label, value string, w int, t config.Theme) []string {
	color := t.Text
	if value == "—" {
		color = t.Muted
	}
	gap := w - ansi.StringWidth(label) - ansi.StringWidth(value)
	if gap >= 1 {
		return []string{paint(label, t.Muted) + strings.Repeat(" ", gap) + paint(value, color)}
	}
	rows := widgetLines(label, w, t.Muted)
	for _, line := range widgetLines(value, w, color) {
		rows = append(rows, strings.Repeat(" ", max(0, w-ansi.StringWidth(line)))+line)
	}
	return rows
}
