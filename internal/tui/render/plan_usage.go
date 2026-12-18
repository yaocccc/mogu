package render

import (
	"cmp"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

// Ported from pi-goui internal/core/render/dashboard_quota.go: the sidebar's
// compact row (PlanUsageLine), hover detail (PlanUsageFrame) and dashboard
// body (meterRows). Plugins supply titles, labels, values and alert colors.

// PlanQuota contains presentation data only. The caller supplies Now (the
// daemon's clock); rendering never reads the clock, credentials or network.
type PlanQuota struct {
	Label            string
	Short            string  // Compact name for the sidebar status line; derived when empty.
	RemainingPercent float64 // Known, finite shares only.
	ResetAt          time.Time
	Now              time.Time
	Tone             string // "", "warning" or "danger"
	More             int    // additional meters in a minimal footer summary
}

// toneColor is the alert color a plugin chose for a meter, or "".
func toneColor(tone string, t config.Theme) string {
	switch tone {
	case "danger":
		return t.Error
	case "warning":
		return t.Warning
	}
	return ""
}

// PluginMeters adapts both sidebar and Dashboard meters for the same renderer.
func PluginMeters(meters []view.PluginMeter, now time.Time) []PlanQuota {
	out := make([]PlanQuota, 0, len(meters))
	for _, v := range meters {
		label := oneLine(v.Label)
		if label == "" || !(v.Percent >= 0 && v.Percent <= 100) {
			continue
		}
		q := PlanQuota{Label: label, Short: oneLine(v.Short), RemainingPercent: v.Percent, Tone: v.Tone, Now: now}
		if v.ResetAt > 0 {
			q.ResetAt = time.UnixMilli(v.ResetAt)
		}
		out = append(out, q)
	}
	return out
}

// PlanDetail is a secondary row in a meter popover.
type PlanDetail struct {
	Label, Value, Tone string
	Spans              []view.PluginSpan
	ResetAt, Now       time.Time
}

// PluginDetails adapts footer detail rows; rows without text are dropped.
func PluginDetails(details []view.PluginFooterDetail, now time.Time) []PlanDetail {
	var out []PlanDetail
	for _, v := range details {
		label, value := oneLine(v.Label), oneLine(v.Value)
		if label == "" || value == "" {
			continue
		}
		d := PlanDetail{Label: label, Value: value, Tone: v.Tone, Spans: v.Spans, Now: now}
		if len(v.Spans) != 0 {
			d.Value = v.Value // preserve whitespace for projection onto the cleaned lines
		}
		if v.ResetAt > 0 {
			d.ResetAt = time.UnixMilli(v.ResetAt)
		}
		out = append(out, d)
	}
	return out
}

// PlanUsageLine is the sidebar summary: meter percentages only, joined
// by dim separators ("12% | 42% | 12%"). When they do not all fit, the
// leading whole percentages are kept and " | …" marks the rest (only the
// first share alone may appear without the mark when nothing more fits). Percentages
// keep their tone colors and are never cut; it returns "" when not even one
// fits. The caller aligns it.
func PlanUsageLine(quotas []PlanQuota, width int, t config.Theme) string {
	if width <= 0 || len(quotas) == 0 {
		return ""
	}
	dim := visualDim(t)
	const separator = " | "
	ellipsisWidth := ansi.StringWidth("…")
	var shares []string
	for i, q := range quotas {
		percent := quotaPercent(q.RemainingPercent)
		// Percentages are ASCII. Each extra share costs at least " | 0%",
		// so if " | …" won't fit, neither will the full list.
		if i > 0 {
			width -= len(separator)
			if len(percent) > width || i+1 < len(quotas) && len(percent)+len(separator)+ellipsisWidth > width {
				if width >= ellipsisWidth {
					shares = append(shares, paint("…", dim))
				}
				break
			}
		} else if len(percent) > width {
			return ""
		}
		width -= len(percent)
		share := paint(percent, cmp.Or(toneColor(q.Tone, t), t.Text))
		if i == 0 && q.More > 0 {
			if more := fmt.Sprintf(" +%d", q.More); len(more) <= width {
				return share + paint(more, dim)
			}
		}
		shares = append(shares, share)
	}
	return strings.Join(shares, paint(separator, dim))
}

// planUsageMinWidth is the width of the "12% | 42% | 12%" summary.
func planUsageMinWidth(quotas []PlanQuota) int {
	if len(quotas) == 0 {
		return 0
	}
	if n := quotas[0].More; n > 0 {
		return len(quotaPercent(quotas[0].RemainingPercent)) + len(fmt.Sprintf(" +%d", n))
	}
	w := 3 * (len(quotas) - 1)
	for i := range quotas {
		w += len(quotaPercent(quotas[i].RemainingPercent))
	}
	return w
}

// PlanUsageFrame is the framed detail shown for the sidebar summary: the
// plugin's title, one row per meter, then one text row per detail, at
// exactly the given outer width.
func PlanUsageFrame(title string, quotas []PlanQuota, width int, t config.Theme, details ...PlanDetail) []string {
	rows, _ := PlanUsageFrameIn(title, quotas, width, math.MaxInt, 0, t, details...)
	return rows
}

// PlanUsageFrameIn is PlanUsageFrame limited to height rows. A taller detail
// keeps its title and border and shows the rows from top, clamped and
// returned, with a position hint in place of the blank line. It is nil when
// even one row cannot fit.
func PlanUsageFrameIn(title string, quotas []PlanQuota, width, height, top int, t config.Theme, details ...PlanDetail) ([]string, int) {
	width = max(5, width)
	inner := width - 4
	body := planUsageRows(quotas, inner, t, details)
	head := "\x1b[1m" + paint(fit(oneLine(title), inner), t.Text) + "\x1b[22m"
	if len(body)+4 <= height {
		return sidebarBox(append([]string{head, ""}, body...), width, t, true, nil), 0
	}
	shown := height - 4
	if shown < 1 {
		return nil, 0
	}
	top = max(0, min(top, len(body)-shown))
	hint := fmt.Sprintf("↕ %d-%d/%d", top+1, top+shown, len(body))
	content := append([]string{head, paint(fit(hint, inner), t.Muted)}, body[top:top+shown]...)
	return sidebarBox(content, width, t, true, nil), top
}

func planUsageRows(quotas []PlanQuota, inner int, t config.Theme, details []PlanDetail) []string {
	content := meterRows(quotas, inner, t)
	for _, d := range details {
		reset := quotaCountdown(&PlanQuota{ResetAt: d.ResetAt, Now: d.Now})
		color := cmp.Or(toneColor(d.Tone, t), t.Text)
		if len(d.Spans) == 0 {
			value := strings.TrimSpace(d.Value + " " + reset)
			content = append(content, valueRow(d.Label, value, inner, t, color)...)
			continue
		}
		// Lay out plain text first. The countdown is not part of the plugin's spans.
		th := t
		th.Text = color
		rows := PluginInlineRows(d.Value, d.Spans, widgetLines(d.Value, inner, ""), th, false)
		if len(rows) == 0 {
			continue
		}
		if reset != "" {
			last := len(rows) - 1
			if ansi.StringWidth(rows[last])+1+len(reset) <= inner {
				rows[last] += " " + paint(reset, color)
			} else {
				rows = append(rows, widgetLines(reset, inner, color)...)
			}
		}
		if gap := inner - ansi.StringWidth(d.Label) - ansi.StringWidth(rows[0]); len(rows) == 1 && gap > 0 {
			content = append(content, paint(d.Label, t.Muted)+strings.Repeat(" ", gap)+rows[0])
			continue
		}
		content = append(content, widgetLines(d.Label, inner, t.Muted)...)
		for _, row := range rows {
			content = append(content, strings.Repeat(" ", max(0, inner-ansi.StringWidth(row)))+row)
		}
	}
	return content
}

// Compact cards keep one line per meter. Give up the countdown before
// cutting a percentage on narrow screens.
func compactMeterRows(quotas []PlanQuota, w int, t config.Theme) []string {
	rows := make([]string, len(quotas))
	for i, q := range quotas {
		share := quotaPercent(q.RemainingPercent)
		value := paint(fit(share, w), cmp.Or(toneColor(q.Tone, t), t.Text))
		if reset := quotaCountdown(&q); reset != "" && len(share)+len(reset)+3 <= w {
			value += " " + paint(reset, t.Muted)
		}
		if room := w - ansi.StringWidth(value); room >= 2 {
			label := ansi.Truncate(q.Label, room-1, "…")
			value = paint(label, t.Text) + strings.Repeat(" ", room-ansi.StringWidth(label)) + value
		}
		rows[i] = value
	}
	return rows
}

// meterRows uses shared columns for the name, rail, share and reset countdown.
func meterRows(quotas []PlanQuota, w int, t config.Theme) []string {
	w = max(1, w)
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
		if c := toneColor(quotas[i].Tone, t); c != "" {
			accent, shareColor = c, c
		}
		if cells < 3 { // No room for a rail: keep the name and both values.
			rows = append(rows, valueRow(item.label, strings.TrimSpace(item.share+" "+item.reset), w, t, shareColor)...)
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
	minutes := max(int64(math.Ceil(q.ResetAt.Sub(q.Now).Minutes())), 0)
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
	return valueRow(label, value, w, t, Variant(value == "—", t.Muted, t.Text))
}

func valueRow(label, value string, w int, t config.Theme, color string) []string {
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
