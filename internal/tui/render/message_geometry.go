package render

import "github.com/yaocccc/mogu/internal/tui/config"

// MessageColumns reports the columns [left, right) of the message area of a
// transcript laid out at width, and whether its style is borderless
// (style2/style3). Bordered styles use the whole width; callers locate
// their frames from the rows instead.
// ToolResultGutter reports style1's expanded tool results, drawn as a
// gutter directly under the call row inside the framed assistant message.
func ToolResultGutter(theme config.Theme) bool { return toolGutter(theme) }

func MessageColumns(width int, theme config.Theme) (left, right int, minimal bool) {
	margin := messageMargin(width, theme)
	return margin, margin + messageArea(width, theme), minimalStyle(theme)
}
