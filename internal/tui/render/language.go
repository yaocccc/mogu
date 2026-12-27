package render

import (
	"time"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

// tr selects Mogu-owned UI copy for the theme's language. Data shown inside
// the copy (names, paths, tool output, model replies) is never translated.
func tr(theme config.Theme, en, zh string) string { return theme.Language.Text(en, zh) }

var zhWeekdays = [...]string{"日", "一", "二", "三", "四", "五", "六"}

// dashboardDate is the heading date in the theme's language.
func dashboardDate(date time.Time, theme config.Theme) string {
	if theme.Language == i18n.Chinese {
		return date.Format("1 月 2 日") + " 周" + zhWeekdays[date.Weekday()]
	}
	return date.Format("Monday, January 2")
}

// countLabel is "n noun(s)" in English and "n 个…" style copy in Chinese
// (zh carries its own measure word).
func countLabel(n int, singular, zh string, theme config.Theme) string {
	if n != 1 {
		singular += "s"
	}
	return Bold(dashboardNumber(int64(n)), theme.Text) + " " + paint(tr(theme, singular, zh), theme.Muted)
}
