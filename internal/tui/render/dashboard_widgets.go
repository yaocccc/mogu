package render

import (
	"cmp"
	"fmt"
	"math"
	"math/big"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func (d Dashboard) activityWidget(w int, t config.Theme) widgetBody {
	cols := heatmapWeeks(w)
	if d.Activity == nil && !d.ActivityLoading {
		return d.missing(w, t)
	}
	window := ActivityWindow{TodayIndex: view.ActivityWeeks*7 - 1}
	if d.Activity != nil {
		window = *d.Activity
	}
	palette := activityPalette(t)
	rows, a := activityRows(window, 0, 0, cols, t, d.ActivityLoading, palette)
	if s := d.stats(); s != nil {
		if total := totalsForWeeks(s, cols); total != nil {
			rows = append(rows, widgetLines(countLabel(total.Sessions, "session", "个会话", t)+" · "+countLabel(total.Projects, "active project", "个活跃项目", t), w, t.Muted)...)
		}
	} else if a.loading {
		rows = append(rows, widgetLines(tr(t, "Loading history…", "正在加载历史…"), w, t.Muted)...)
	}
	return widgetBody{rows: rows, activity: a}
}

func activityShare(n, total float64) string {
	pct := fmt.Sprintf("%.0f%%", 100*n/total)
	return Variant(n > 0 && pct == "0%", "<1%", pct)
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

func measured(value string, nonzero bool, color string, t config.Theme) string {
	return paint(value, Variant(nonzero, color, t.Muted))
}

func (d Dashboard) todayWidget(w int, t config.Theme) widgetBody {
	s := d.stats()
	if s == nil {
		return d.missing(w, t)
	}
	var rows []string
	for _, m := range []struct {
		label string
		n     int
	}{{tr(t, "Sessions", "会话"), s.TodaySessions}, {tr(t, "Turns", "轮次"), s.TodayTurns}, {tr(t, "Active projects", "活跃项目"), s.TodayProjects}, {tr(t, "Tool calls", "工具调用"), s.TodayTools}} {
		value := dashboardNumber(int64(m.n))
		rows = append(rows, metricRow(paint(m.label, t.Muted), measured(value, m.n != 0, t.Text, t), w-len(value)-2, w)...)
	}
	return widgetBody{rows: rows}
}

func (d Dashboard) worktreeWidget(w int, t config.Theme) widgetBody {
	g := d.Git
	if g == nil {
		s := Variant(d.GitReady, tr(t, "Not a worktree or Git unavailable", "不是 Git 工作区或 Git 不可用"), tr(t, "Checking Git…", "正在检查 Git…"))
		return widgetBody{rows: widgetLines(s, w, t.Muted)}
	}
	state, color := countLabel(g.ChangedFiles, "changed file", "个文件有改动", t), t.Muted
	switch {
	case g.Truncated:
		state, color = dashboardNumber(int64(g.ChangedFiles))+tr(t, "+ changed files · partial", "+ 个文件有改动 · 不完整"), t.Warning
	case g.Conflicts > 0:
		state, color = state+tr(t, " · conflicts", " · 有冲突"), t.Error
	case g.ChangedFiles == 0:
		state, color = tr(t, "clean", "无改动"), t.Success
	}
	status := paint(oneLine(g.Branch), t.Text) + paint(" · ", t.Muted) + paint(state, color)
	if d.GitCached {
		status += paint(tr(t, " · cached", " · 缓存"), t.Muted)
	}
	rows := wrapWidget(status, w)
	if g.LinesKnown {
		diff := measured("+"+dashboardNumber(int64(g.AddedLines)), g.AddedLines != 0, t.Success, t) + "  " +
			measured("−"+dashboardNumber(int64(g.DeletedLines)), g.DeletedLines != 0, t.Error, t)
		rows = append(rows, wrapWidget(diff, w)...)
	} else {
		rows = append(rows, widgetLines(tr(t, "Tracked lines unavailable", "已跟踪文件的行数不可用"), w, t.Muted)...)
	}
	return widgetBody{rows: rows}
}

func (d Dashboard) modelWidget(w int, t config.Theme) widgetBody {
	s := d.stats()
	if s == nil {
		return d.missing(w, t)
	}
	// The wire omits an empty list, so nil and empty both mean no activity
	// (pi-goui's nil marked legacy caches, which Mogu never reads).
	if len(s.Models) == 0 {
		return widgetBody{rows: widgetLines(tr(t, "No model activity", "暂无模型活动"), w, t.Muted)}
	}
	// History is ranked by response count. Reserve one of the four rows for
	// Other only if there are more models than fit.
	named := s.Models
	if len(named) > 4 {
		named = named[:3]
	}
	// Use a quiet accent-to-gray ramp; reserve status colors for actual status.
	ar, ag, ab, _ := lipgloss.Color(t.Accent).RGBA()
	mr, mg, mb, _ := lipgloss.Color(t.Muted).RGBA()
	var colors [4]string
	for i, parts := range [...]uint32{3, 2, 1, 0} {
		tint := func(a, m uint32) uint32 { return (parts*a + (4-parts)*m) / 4 >> 8 }
		colors[i] = fmt.Sprintf("#%02x%02x%02x", tint(ar, mr), tint(ag, mg), tint(ab, mb))
	}
	// Assign colors by name, independently of display rank, so a change in
	// shares doesn't recolor an unchanged set of models.
	named = slices.Clone(named)
	slices.SortFunc(named, func(a, b view.ActivityCount) int { return strings.Compare(a.Name, b.Name) })
	type segment struct {
		view.ActivityCount
		color string
	}
	models := make([]segment, 0, 4)
	total := 0
	for i, c := range named {
		models = append(models, segment{c, colors[i]})
		total += c.Count
	}
	if len(named) < len(s.Models) {
		other := 0
		for _, c := range s.Models[len(named):] {
			other += c.Count
		}
		models = append(models, segment{view.ActivityCount{Name: tr(t, "Other", "其他"), Count: other}, t.Muted})
		total += other
	}
	if total == 0 {
		return widgetBody{rows: widgetLines(tr(t, "No model activity", "暂无模型活动"), w, t.Muted)}
	}
	slices.SortStableFunc(models, func(a, b segment) int { return cmp.Compare(b.Count, a.Count) })
	var rows []string
	cells := w - len(models) + 1 // one blank cell between segments
	if cells >= len(models) {
		var bar strings.Builder
		used, running := 0, 0
		for i, model := range models {
			running += model.Count
			end := max(used+1, min(cells-(len(models)-i-1), int(math.Round(float64(running)/float64(total)*float64(cells)))))
			if i > 0 {
				bar.WriteByte(' ')
			}
			bar.WriteString(paint(strings.Repeat("━", end-used), model.color))
			used = end
		}
		rows = append(rows, bar.String())
	}
	for _, model := range models {
		pct := activityShare(float64(model.Count), float64(total))
		nameWidth := w - ansi.StringWidth(pct) - 4 // marker, space and a two-cell value gutter
		nameColor := Variant(model.color == t.Muted, t.Muted, t.Text)
		marker := paint("■", model.color)
		if nameWidth < 1 {
			rows = append(rows, widgetLines("■ "+oneLine(model.Name)+" "+pct, w, nameColor)...)
			continue
		}
		label := widgetLines(model.Name, nameWidth, nameColor)
		if len(label) == 0 {
			label = []string{"—"}
		}
		rows = append(rows, metricRow(marker+" "+label[0], paint(pct, t.Text), w-ansi.StringWidth(pct)-2, w)...)
		for _, part := range label[1:] {
			rows = append(rows, "  "+part)
		}
	}
	return widgetBody{rows: rows}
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

func (d Dashboard) tokenWidget(w int, t config.Theme) widgetBody {
	s := d.stats()
	if s == nil {
		return d.missing(w, t)
	}
	var rows []string
	amount := func(label string, n int64, field uint8) {
		value := "—"
		if s.TokenKnown&field != 0 {
			value = dashboardNumber(n)
		}
		rows = append(rows, tokenRow(label, value, w, t)...)
	}
	amount(tr(t, "Uncached input", "未缓存输入"), s.Input, tokenInput)
	amount(tr(t, "Output", "输出"), s.Output, tokenOutput)

	rows = append(rows, "")
	amount(tr(t, "Reused input", "复用输入"), s.CacheRead, tokenCacheRead)
	label := tr(t, "Cache hit", "缓存命中")
	if s.CacheHit == nil {
		return widgetBody{rows: append(rows, tokenRow(label, "—", w, t)...)}
	}
	share := *s.CacheHit
	pct := fmt.Sprintf("%.1f%%", 100*share)
	cells := w - ansi.StringWidth(label) - ansi.StringWidth(pct) - 2
	if cells < 1 {
		return widgetBody{rows: append(rows, tokenRow(label, pct, w, t)...)}
	}
	filled := int(math.Round(share * float64(cells)))
	if cells > 1 && share > 0 && share < 1 {
		filled = min(cells-1, max(1, filled))
	}
	rail := paint(strings.Repeat("━", filled), t.Accent) + paint(strings.Repeat("─", cells-filled), t.Border)
	rows = append(rows, paint(label, t.Muted)+" "+rail+" "+paint(pct, t.Text))
	return widgetBody{rows: rows}
}

func (d Dashboard) projectWidget(w int, t config.Theme) widgetBody {
	if d.stats() == nil {
		return d.missing(w, t)
	}
	return projectDistribution(d.stats().Projects, w, t)
}

type projectRow struct {
	name, turns, share string
	n                  float64
	other              bool
}

// The history snapshot is already sorted by turns, with stable name tie-breaks.
// Keep only four named contributors even if history contains thousands of paths.
func projectDistribution(counts []view.ActivityCount, w int, t config.Theme) widgetBody {
	w = max(1, w)
	if len(counts) == 0 {
		return widgetBody{rows: widgetLines(tr(t, "No project activity", "暂无项目活动"), w, t.Muted)}
	}
	top := counts[:min(4, len(counts))]
	var items []projectRow
	var total, peak float64
	for _, c := range top {
		name := filepath.Base(c.Name)
		for _, peer := range top {
			if peer.Name != c.Name && filepath.Base(peer.Name) == name {
				name = c.Name
				break
			}
		}
		items = append(items, projectRow{name: oneLine(name), turns: strconv.Itoa(c.Count), n: float64(c.Count)})
	}
	if len(counts) > len(top) {
		// Keep the exact remainder even if several large individual counts sum past int64.
		var rest, term big.Int
		for _, c := range counts[len(top):] {
			rest.Add(&rest, term.SetInt64(int64(c.Count)))
		}
		n, _ := rest.Float64()
		items = append(items, projectRow{name: tr(t, "Other", "其他"), turns: rest.String(), n: n, other: true})
	}
	for _, item := range items {
		total += item.n
		peak = max(peak, item.n)
	}
	nameWidth, turnWidth, pctWidth := 0, 0, 0
	for i := range items {
		item := &items[i]
		item.share = "—"
		if total > 0 {
			item.share = activityShare(item.n, total)
		}
		nameWidth = max(nameWidth, ansi.StringWidth(item.name))
		turnWidth = max(turnWidth, len(item.turns))
		pctWidth = max(pctWidth, ansi.StringWidth(item.share))
	}
	// Reserve the numeric columns first, then a readable label and an eighth-cell plot.
	available := w - turnWidth - pctWidth - 3
	plotWidth := max(0, min(18, available-min(nameWidth, max(5, available-12))))
	nameWidth = available - plotWidth
	if plotWidth == 0 {
		nameWidth++ // No gutter after an omitted plot.
	}
	var rows []string
	seen := map[string]bool{}
	for i, item := range items {
		if nameWidth < 1 { // Not even one name cell fits beside the numeric columns.
			rows = append(rows, paint(fit(item.name, w), t.Muted))
			rows = append(rows, widgetLines(item.turns+" "+item.share, w, t.Text)...)
			continue
		}
		name := fit(item.name, nameWidth)
		if seen[name] { // Very long identical prefixes must not collapse to an identical displayed label.
			rank := strconv.Itoa(i + 1)
			name = rank
			if nameWidth > len(rank)+1 {
				name += " " + fit(item.name, nameWidth-len(rank)-1)
			}
		}
		seen[name] = true
		color := Variant(item.other, t.Muted, t.Text)
		line := paint(name, color) + strings.Repeat(" ", nameWidth-ansi.StringWidth(name)+1)
		if plotWidth > 0 {
			line += paint(horizontalTurns(item.n, peak, plotWidth), t.Accent) + " "
		}
		line += strings.Repeat(" ", turnWidth-len(item.turns)) + paint(item.turns, t.Text) + strings.Repeat(" ", pctWidth-ansi.StringWidth(item.share)+1) + paint(item.share, t.Muted)
		rows = append(rows, line)
	}
	return widgetBody{rows: rows}
}

func horizontalTurns(n, peak float64, cells int) string {
	units := 0
	if n > 0 && peak > 0 {
		units = max(1, min(cells*8, int(math.Round(n/peak*float64(cells*8)))))
	}
	bar := strings.Repeat("█", units/8)
	if part := units % 8; part != 0 {
		bar += string([]rune(" ▏▎▍▌▋▊▉")[part])
	}
	return bar + strings.Repeat(" ", cells-(units+7)/8)
}

func (d Dashboard) weeklyWidget(w int, t config.Theme) widgetBody {
	a := d.Activity
	if d.stats() == nil || a.TodayIndex < 6 || a.TodayIndex >= len(a.Counts) {
		return d.missing(w, t)
	}
	w = max(1, w)
	counts := a.Counts[a.TodayIndex-6 : a.TodayIndex+1]
	peak := 0
	for _, n := range counts {
		peak = max(peak, n)
	}
	const height = 4
	var levels [7]int
	var days, values [7]string
	for i, n := range counts {
		days[i] = shortWeekday(a.Start.AddDate(0, 0, a.TodayIndex-6+i), t)
		values[i] = strconv.Itoa(n)
		if n > 0 {
			levels[i] = max(1, min(height*8, int(math.Round(float64(n)/float64(peak)*(height*8)))))
		}
	}
	// A band uses three cells per day and a gutter between columns, so both
	// dates and exact counts stay separable. Narrow bands share the same scale.
	across := min(7, max(1, (w+1)/4))
	var rows []string
	for first := 0; first < 7; first += across {
		last := min(7, first+across)
		if first > 0 {
			rows = append(rows, "")
		}
		var band [height + 2]strings.Builder
		inline := true
		// Don't spread seven dates across a wide widget. Fit their labels
		// and exact values, keeping a single-cell gutter between columns.
		space := min(w-(across-1), across*max(3, len(strconv.Itoa(peak))))
		for i := first; i < last; i++ {
			col := i - first
			cells := space / across
			if col < space%across {
				cells++
			}
			color := Variant(i == 6, t.Accent, t.Muted)
			write := func(row int, s, c string) {
				pad := cells - ansi.StringWidth(s)
				if col > 0 {
					band[row].WriteByte(' ')
				}
				band[row].WriteString(strings.Repeat(" ", pad/2) + paint(s, c) + strings.Repeat(" ", pad-pad/2))
			}
			for row := 0; row < height; row++ {
				part := max(0, min(8, levels[i]-(height-row-1)*8))
				glyph := string([]rune(" ▁▂▃▄▅▆▇█")[part])
				write(row, strings.Repeat(glyph, min(2, cells)), color)
			}
			if cells >= 3 {
				write(height, days[i], color)
			}
			if cells < 3 || len(values[i]) > cells {
				inline = false
			} else {
				write(height+1, values[i], t.Text)
			}
		}
		for row := 0; row < height; row++ {
			rows = append(rows, band[row].String())
		}
		if w >= 3 {
			rows = append(rows, band[height].String())
		}
		if inline {
			rows = append(rows, band[height+1].String())
			continue
		}
		// An exact count can exceed a bar's column. Keep the plot and label the
		// values below it instead of rounding, clipping or splitting columns.
		for i := first; i < last; i++ {
			color := Variant(i == 6, t.Accent, t.Muted)
			if 4+len(values[i]) <= w {
				rows = append(rows, paint(days[i], color)+" "+paint(values[i], t.Text))
			} else {
				rows = append(rows, widgetLines(days[i], w, color)...)
				rows = append(rows, widgetLines(values[i], w, t.Text)...)
			}
		}
	}
	return widgetBody{rows: rows}
}
