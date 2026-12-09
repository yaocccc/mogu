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
	bubbleWidth := width
	if width >= 20 {
		bubbleWidth = width * 4 / 5
	}
	contentWidth := max(1, bubbleWidth-4)
	budget := max(1, maxRows-3) // frame and editing hint
	body := markdown(strings.Join(messages, "\n\n"), contentWidth, theme, true)
	if len(body) > budget {
		body = append(body[:budget-1], paint(fit("…", contentWidth), theme.Muted))
	}
	body = append(body, paint(fit(hint+" · "+tr(theme, "edit", "编辑"), contentWidth), theme.Muted))
	if width >= 8 {
		title := tr(theme, "You · queued", "你 · 排队中")
		body, bubbleWidth = compactBubble(body, title, bubbleWidth)
		body, _ = frameContent(body, title, bubbleWidth, "user", true, width, theme)
	}
	return body
}
