package render

import (
	"strings"

	"github.com/yaocccc/mogu/internal/tui/config"
)

// Queued renders pending messages in one bounded, right-aligned user bubble.
func Queued(messages []string, hint string, width, maxRows int, theme config.Theme) []string {
	if len(messages) == 0 {
		return nil
	}
	width = max(1, width)
	outside := width
	width = messageArea(width, theme) // Same margins as sent user messages.
	bubbleWidth := width
	if width >= 20 {
		bubbleWidth = width * 4 / 5
	}
	contentWidth := userBodyWidth(bubbleWidth, theme)
	budget := max(1, maxRows-3) // title, editing hint and closing row
	if theme.MessageStyle == config.MessageStyle2 && width >= 8 {
		budget = max(1, maxRows-2) // style2 bubbles have no closing row
	}
	body := markdown(strings.Join(messages, "\n\n"), contentWidth, theme, true)
	if len(body) > budget {
		body = append(body[:budget-1], paint(fit("…", contentWidth), theme.Muted))
	}
	body = append(body, paint(fit(hint+" · "+tr(theme, "edit", "编辑"), contentWidth), theme.Muted))
	if width >= 8 {
		title := tr(theme, "You · queued", "你 · 排队中")
		body, bubbleWidth = messageBubble(body, title, bubbleWidth, theme)
		body, _ = frameContent(body, title, bubbleWidth, "user", true, width, theme)
	}
	return withMargins(body, "user", outside, theme)
}
