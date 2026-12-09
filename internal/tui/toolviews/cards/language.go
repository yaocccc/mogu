package cards

import "github.com/yaocccc/mogu/internal/tui/config"

// tr selects Mogu-owned card copy for the theme's language. Tool data shown
// in a card (titles, answers, summaries, output) is never translated.
func tr(theme config.Theme, en, zh string) string { return theme.Language.Text(en, zh) }
