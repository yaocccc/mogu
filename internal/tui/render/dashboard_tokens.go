package render

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
)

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
			value := strconv.FormatInt(tenths/10, 10)
			if tenths%10 != 0 {
				value += "." + strconv.FormatInt(tenths%10, 10)
			}
			return value + u.suffix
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
