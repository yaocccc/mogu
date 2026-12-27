package render

import "github.com/yaocccc/mogu/internal/tui/config"

// tr selects Mogu-owned UI copy for the theme's language. Data shown inside
// the copy (names, paths, tool output, model replies) is never translated.
func tr(theme config.Theme, en, zh string) string { return theme.Language.Text(en, zh) }
