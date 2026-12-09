package render

import (
	"time"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

// tr selects Mogu-owned UI copy for the theme's language. Data shown inside
// the copy (names, paths, tool output, model replies) is never translated.
func tr(theme config.Theme, en, zh string) string { return theme.Language.Text(en, zh) }

// optionalLanguage reads the optional trailing language of layout helpers
// that have no theme; omitted means the default (English) copy.
func optionalLanguage(langs []i18n.Language) i18n.Language {
	if len(langs) > 0 {
		return langs[0]
	}
	return ""
}

var zhWeekdays = [...]string{"日", "一", "二", "三", "四", "五", "六"}

// dashboardDate is the heading date in the theme's language.
func dashboardDate(date time.Time, theme config.Theme) string {
	if theme.Language == i18n.Chinese {
		return date.Format("1月2日") + " 星期" + zhWeekdays[date.Weekday()]
	}
	return date.Format("Monday, January 2")
}

// shortWeekday labels a weekly chart column; it must fit three cells.
func shortWeekday(date time.Time, theme config.Theme) string {
	if theme.Language == i18n.Chinese {
		return zhWeekdays[date.Weekday()]
	}
	return date.Format("Mon")
}

// countLabel is "n noun(s)" in English and "n 个…" style copy in Chinese
// (zh carries its own measure word).
func countLabel(n int, singular, zh string, theme config.Theme) string {
	if theme.Language == i18n.Chinese {
		return dashboardNumber(int64(n)) + " " + zh
	}
	if n != 1 {
		singular += "s"
	}
	return dashboardNumber(int64(n)) + " " + singular
}
