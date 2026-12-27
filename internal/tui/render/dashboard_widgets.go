package render

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

// The overview has its own frame and occupies a full band in the widget grid.
func (d Dashboard) overview(widget dashboardWidget, width int, t config.Theme) ([]string, *dashboardActivity) {
	title := tr(t, widget.title, widget.titleZh)
	date := ""
	if !d.Date.IsZero() {
		date = dashboardDate(d.Date, t)
		if width < 48 || ansi.StringWidth(title+date)+10 > width {
			date = tr(t, d.Date.Format("Mon, Jan 2"), d.Date.Format("1/2")+" 周"+zhWeekdays[d.Date.Weekday()])
		}
	}

	// On very small terminals, use every available cell for the data.
	if width < 22 {
		rows := widgetLines(title, width, t.Text)
		if date != "" {
			rows = append(rows, widgetLines(date, width, t.Muted)...)
		}
		body, a := d.overviewBody(width, t)
		if a != nil {
			a.gridRow += len(rows)
		}
		return append(rows, body...), a
	}
	pad := 1
	if width >= 64 {
		pad = 2
	}
	w := width - 2*pad - 2
	body, a := d.overviewBody(w, t)
	border := func(s string) string { return paint(s, t.Border) }
	top := border("╭─") + " " + Bold(title, t.Text) + " "
	right := border("─╮")
	if date != "" {
		right = " " + paint(date, t.Muted) + " " + right
	}
	if ansi.StringWidth(top+right) >= width {
		body = append([]string{paint(date, t.Muted)}, body...)
		right = border("─╮")
		if a != nil {
			a.gridRow++
		}
	}
	rows := []string{top + border(strings.Repeat("─", width-ansi.StringWidth(top+right))) + right}
	side := border("│")
	space := strings.Repeat(" ", pad)
	blank := side + strings.Repeat(" ", width-2) + side
	rows = append(rows, blank)
	if a != nil {
		a.gridRow += len(rows)
		a.left += pad + 1
	}
	for _, line := range body {
		rows = append(rows, side+space+line+strings.Repeat(" ", w-ansi.StringWidth(line))+space+side)
	}
	return append(rows, blank, border("╰"+strings.Repeat("─", width-2)+"╯")), a
}

func (d Dashboard) overviewBody(w int, t config.Theme) ([]string, *dashboardActivity) {
	s := d.stats()
	if s == nil {
		rows := d.missing(w, t).rows
		if d.Activity == nil && !d.ActivityLoading {
			return rows, nil
		}
		grid, a := d.overviewActivity(w, t)
		a.gridRow += len(rows) + 1
		return append(append(rows, ""), grid...), a
	}
	wide := w >= 74
	today := []overviewMetric{
		{tr(t, "Sessions", "会话"), dashboardNumber(int64(s.TodaySessions))},
		{tr(t, "Turns", "轮次"), dashboardNumber(int64(s.TodayTurns))},
		{tr(t, "Active projects", "活跃项目"), dashboardNumber(int64(s.TodayProjects))},
		{tr(t, "Tool calls", "工具调用"), dashboardNumber(int64(s.TodayTools))},
	}
	rows := metricColumns(Bold(tr(t, "Today", "今日"), t.Accent), today, w, wide, t)
	left := w
	const gap = 4
	if wide {
		rows = append(rows, "", paint(strings.Repeat("─", w), t.Border))
		left = w/2 + 2
	}
	rows = append(rows, "")
	grid, a := d.overviewActivity(left, t)
	a.gridRow += len(rows)
	if !wide {
		rows = append(rows, grid...)
		return append(append(rows, ""), tokenRows(s, w, false, t)...), a
	}
	tokens := tokenRows(s, w-left-gap, true, t)
	for i := 0; i < max(len(grid), len(tokens)); i++ {
		line := at(grid, i)
		rows = append(rows, line+strings.Repeat(" ", left+gap-ansi.StringWidth(line))+at(tokens, i))
	}
	return rows, a
}

// Keep the period and totals on one line when possible, without clipping numbers.
func overviewHeading(left, right string, w int) []string {
	if gap := w - ansi.StringWidth(left) - ansi.StringWidth(right); gap >= 1 {
		return []string{left + strings.Repeat(" ", gap) + right}
	}
	return append(wrapWidget(left, w), wrapWidget(right, w)...)
}

func (d Dashboard) overviewActivity(w int, t config.Theme) ([]string, *dashboardActivity) {
	window := ActivityWindow{TodayIndex: view.ActivityDays - 1}
	if d.Activity != nil {
		window = *d.Activity
	}
	labels := 0
	if w >= 12 {
		labels = 3
	}
	weeks := activityOffsets(window, w-labels)
	cols := len(weeks)
	period := Bold(tr(t, fmt.Sprintf("Last %d %s", cols, Variant(cols == 1, "week", "weeks")), fmt.Sprintf("近 %d 周", cols)), t.Accent)
	rows := wrapWidget(period, w)
	if s := d.stats(); s != nil {
		if total := totalsForWeeks(s, cols); total != nil {
			summary := countLabel(total.Sessions, "session", "个会话", t) + paint(" · ", t.Muted) + countLabel(total.Projects, "active project", "个活跃项目", t)
			rows = overviewHeading(period, summary, w)
		}
	}
	if labels > 0 && !window.Start.IsZero() {
		var months strings.Builder
		end := 0
		for col, x := range weeks {
			day := window.Start.AddDate(0, 0, (view.ActivityWeeks-cols+col)*weekDays)
			if col > 0 && day.Day() > 7 || col == 0 && cols > 1 && day.Day() > 21 {
				continue
			}
			label := tr(t, day.Format("Jan"), day.Format("1月"))
			x = min(x+labels, w-ansi.StringWidth(label))
			if x > end {
				months.WriteString(strings.Repeat(" ", x-end))
				months.WriteString(label)
				end = x + ansi.StringWidth(label)
			}
		}
		rows = append(rows, "", paint(months.String(), t.Muted))
	}
	grid, a := activityRows(window, len(rows), labels, weeks, t, d.ActivityLoading, activityPalette(t))
	for i, row := range grid {
		label := ""
		if labels > 0 && i%2 == 0 {
			label = tr(t, []string{"Mo", "We", "Fr", "Su"}[i/2], zhWeekdays[(i+1)%7])
		}
		rows = append(rows, paint(label, t.Muted)+strings.Repeat(" ", labels-ansi.StringWidth(label))+row)
	}
	return rows, a
}

type overviewMetric struct{ label, value string }

// Inline metrics are separated by rules; compact columns stack labels and values.
// At the smallest widths even the labels cannot sit side-by-side, so use rows.
func metricColumns(title string, metrics []overviewMetric, w int, inline bool, t config.Theme) []string {
	var rows []string
	var labels, values []string
	size, stacked := 0, 0
	for _, m := range metrics {
		label, value := ansi.StringWidth(m.label), ansi.StringWidth(m.value)
		size += label + value + 2
		stacked += max(label, value)
	}
	if inline && size+ansi.StringWidth(title)+2+3*(len(metrics)-1) <= w {
		parts := []string{title}
		for i, m := range metrics {
			if i > 0 {
				parts = append(parts, paint("│", t.Border))
			}
			parts = append(parts, paint(m.label, t.Muted)+"  "+Bold(m.value, t.Text))
		}
		return []string{spreadMetrics(parts, w)}
	}
	if title != "" {
		if stacked+len(metrics)+ansi.StringWidth(title) <= w {
			labels = append(labels, title)
			values = append(values, strings.Repeat(" ", ansi.StringWidth(title)))
		} else {
			rows = append(rows, wrapWidget(title, w)...)
		}
	}
	if stacked+len(metrics)-1 > w {
		for _, m := range metrics {
			rows = append(rows, tokenRow(m.label, m.value, w, t)...)
		}
		return rows
	}
	for _, m := range metrics {
		label, value := paint(m.label, t.Muted), Bold(m.value, t.Text)
		diff := ansi.StringWidth(label) - ansi.StringWidth(value)
		labels = append(labels, label+strings.Repeat(" ", max(0, -diff)))
		values = append(values, value+strings.Repeat(" ", max(0, diff)))
	}
	return append(rows, spreadMetrics(labels, w), spreadMetrics(values, w))
}

func spreadMetrics(parts []string, w int) string {
	space := w - ansi.StringWidth(strings.Join(parts, ""))
	var row strings.Builder
	for i, part := range parts {
		if i > 0 {
			gap := space / (len(parts) - i)
			row.WriteString(strings.Repeat(" ", gap))
			space -= gap
		}
		row.WriteString(part)
	}
	return row.String()
}

// Metric rows align at ordinary widths and fall back to wrapping rather than clipping digits.
func metricRow(label, value string, labelWidth, w int) []string {
	n := ansi.StringWidth(label)
	gap := max(1, labelWidth-n+2)
	if n+gap+ansi.StringWidth(value) <= w {
		return []string{label + strings.Repeat(" ", gap) + value}
	}
	return wrapWidget(label+" "+value, w)
}

func (d Dashboard) shortcutsWidget(w int, t config.Theme) widgetBody {
	var rows []string
	keyWidth := 9 // shift+tab; all four default descriptions start on the same cell.
	for _, shortcut := range d.Shortcuts {
		keyWidth = max(keyWidth, ansi.StringWidth(oneLine(shortcut.Key)))
	}
	for _, shortcut := range d.Shortcuts {
		rows = append(rows, metricRow(paint(oneLine(shortcut.Key), t.Accent), paint(oneLine(shortcut.Label), t.Muted), keyWidth, w)...)
	}
	return widgetBody{rows: rows}
}

// Compact nonnegative counts. Promote before rounding would produce 1000
// of the smaller unit; use scientific notation beyond the supported units.
func dashboardNumber(n int64) string {
	if n < 1000 {
		return strconv.FormatInt(n, 10)
	}
	for _, u := range [...]struct {
		scale  int64
		suffix string
	}{{1000, "K"}, {1_000_000, "M"}, {1_000_000_000, "B"}} {
		if n < 1000*u.scale-u.scale/20 {
			tenths := (n + u.scale/20) / (u.scale / 10)
			return strconv.FormatFloat(float64(tenths)/10, 'f', -1, 64) + u.suffix
		}
	}
	return strconv.FormatFloat(float64(n), 'g', 3, 64)
}

func tokenRows(s *view.DashboardStats, w int, wide bool, t config.Theme) []string {
	amount := func(n int64, field uint8) string {
		if s.TokenKnown&field == 0 {
			return "—"
		}
		return dashboardNumber(n)
	}
	metrics := []overviewMetric{
		{tr(t, "Uncached input", "未缓存输入"), amount(s.Input, tokenInput)},
		{tr(t, "Reused input", "复用输入"), amount(s.CacheRead, tokenCacheRead)},
		{tr(t, "Output", "输出"), amount(s.Output, tokenOutput)},
	}
	rows := overviewHeading(Bold(tr(t, "Last 7 days", "近 7 天"), t.Accent), Bold(tr(t, "Token usage", "Token 用量"), t.Text), w)
	rows = append(rows, "")
	if wide {
		for _, m := range metrics {
			rows = append(rows, alignValueRows(m.label, []string{Bold(m.value, t.Text)}, w, t)...)
			rows = append(rows, "")
		}
	} else {
		rows = append(rows, metricColumns("", metrics, w, false, t)...)
		rows = append(rows, "")
	}
	label := tr(t, "Cache hit", "缓存命中率")
	if s.CacheHit == nil || math.IsNaN(*s.CacheHit) || math.IsInf(*s.CacheHit, 0) {
		return append(rows, tokenRow(label, "—", w, t)...)
	}
	share := min(1.0, max(0.0, *s.CacheHit))
	pct := fmt.Sprintf("%.1f%%", 100*share)
	cells := w
	if !wide {
		cells -= ansi.StringWidth(label) + ansi.StringWidth(pct) + 2
		if cells < 1 {
			return append(rows, valueRow(label, pct, w, t, t.Accent)...)
		}
	}
	filled := int(math.Round(share * float64(cells)))
	if cells > 1 && share > 0 && share < 1 {
		filled = min(cells-1, max(1, filled))
	}
	rail := meterRail(filled, cells, t.Accent, t.Border)
	if wide {
		return append(append(rows, overviewHeading(paint(label, t.Muted), Bold(pct, t.Accent), w)...), rail)
	}
	return append(rows, paint(label, t.Muted)+" "+rail+" "+Bold(pct, t.Accent))
}
