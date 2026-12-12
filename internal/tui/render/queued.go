package render

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/tui/config"
)

// Queued renders pending messages in one bounded, right-aligned user bubble.
func Queued(messages []string, hint string, width, maxRows int, theme config.Theme) []string {
	if len(messages) == 0 {
		return nil
	}
	return queuedBubble(messages, nil, hint+" · "+tr(theme, "edit", "编辑"), width, maxRows, theme)
}

// QueueEntry keeps input text separate from its frozen route label.
type QueueEntry struct {
	Text, Detail string
}

// QueuedInputs reserves a row for each input before spending rows on labels.
func QueuedInputs(entries []QueueEntry, hint string, width, maxRows int, theme config.Theme) []string {
	if len(entries) == 0 {
		return nil
	}
	return queuedBubble(nil, entries, hint, width, maxRows, theme)
}

func queuedBubble(messages []string, entries []QueueEntry, hint string, width, maxRows int, theme config.Theme) []string {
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
	if hint == "" {
		budget++
	}
	var body []string
	if len(entries) == 0 {
		body = markdown(strings.Join(messages, "\n\n"), contentWidth, theme, true)
		if len(body) > budget {
			body = append(body[:budget-1], paint(fit("…", contentWidth), theme.Muted))
		}
	} else {
		body = queueEntryRows(entries, contentWidth, budget, theme)
	}
	if hint != "" {
		body = append(body, paint(fit(hint, contentWidth), theme.Muted))
	}
	if width >= 8 {
		title := tr(theme, "You · queued", "你 · 排队中")
		body, bubbleWidth = messageBubble(body, title, bubbleWidth, theme)
		body, _ = frameContent(body, title, bubbleWidth, "user", true, width, theme)
	}
	return withMargins(body, "user", outside, theme)
}

// Keep each redraw bounded even when the author pasted a large draft.
func queueLine(s string) string {
	if len(s) > 1024 {
		n := 1024
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n] + "…"
	}
	return strings.Join(strings.Fields(Clean(s)), " ")
}

func queueEntryRows(entries []QueueEntry, width, budget int, theme config.Theme) []string {
	var rows []string
	for i, entry := range entries {
		left, remaining := budget-len(rows), len(entries)-i
		if left == 0 {
			break
		}
		if left == 1 && remaining > 1 && budget > 1 {
			more := fmt.Sprintf(tr(theme, "… %d more", "… 还有 %d 条"), remaining)
			rows = append(rows, paint(fit(more, width), theme.Muted))
			break
		}
		text, detail := queueLine(entry.Text), queueLine(entry.Detail)
		space := max(1, left/remaining)
		if space == 1 {
			if detail != "" {
				text += " · " + detail
			}
			rows = append(rows, fit(text, width))
			continue
		}
		if detail != "" {
			space--
		}
		lines := visualWrap(text, width)
		if len(lines) > space {
			lines = lines[:space]
			lines[space-1] = fit(lines[space-1]+"…", width)
		}
		rows = append(rows, lines...)
		if detail != "" {
			rows = append(rows, paint(fit(detail, width), theme.Muted))
		}
	}
	return rows
}
