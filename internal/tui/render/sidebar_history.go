package render

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// HistoryAction is a pager button; Pager can combine both flags.
type HistoryAction uint8

const (
	HistoryMore HistoryAction = 1 << iota
	HistoryLess
)

type historyButton struct {
	action       HistoryAction
	start, width int
}

// Use the same padded cells in both languages so hits need no theme.
func historyButtons(mask HistoryAction, inner int) []historyButton {
	var buttons []historyButton
	for _, action := range []HistoryAction{HistoryMore, HistoryLess} {
		if mask&action != 0 {
			buttons = append(buttons, historyButton{action: action})
		}
	}
	n := len(buttons)
	if n == 0 || inner < 2*n-1 {
		return nil
	}
	// Reserve the left inset before sizing both targets so the first
	// label stays aligned with the titles when Show less appears.
	inset := min(1, inner-(2*n-1))
	width := min(13, (inner-inset-(n-1))/n)
	for i := range buttons {
		buttons[i].start = Variant(i == 0, inset, inner-width)
		buttons[i].width = width
	}
	return buttons
}

const headingButtonWidth = 3

type headingButton struct {
	action, icon string
	start        int
}

// Heading buttons use three cells each, with a one-cell inset on each side.
func headingButtons(row SessionRow, inner int) []headingButton {
	var buttons []headingButton
	if row.Hovered && row.Actions {
		buttons = append(buttons, headingButton{action: "actions", icon: projectMoreLabel})
	}
	if row.Hovered && row.Add {
		buttons = append(buttons, headingButton{action: "add", icon: "+"})
	}
	if row.Grouping {
		buttons = append(buttons, headingButton{action: "group", icon: ""})
	}
	// Leave room for the leading icon and label on narrow terminals.
	for len(buttons) > 0 && inner < len(buttons)*headingButtonWidth+3 {
		buttons = buttons[1:]
	}
	for i := range buttons {
		buttons[i].start = inner - (len(buttons)-i)*headingButtonWidth
	}
	return buttons
}

// SidebarMenuInset locates the keyboard trigger relative to the final content
// cell. Project controls normally appear only on hover.
func SidebarMenuInset(row SessionRow, inner int) int {
	row.Hovered = true
	for _, b := range headingButtons(row, inner) {
		if b.action == "actions" || b.action == "group" {
			return inner - 1 - (b.start + headingButtonWidth/2)
		}
	}
	return 0
}

// SidebarRowActionAt tests a content-relative column using the painted spans.
func SidebarRowActionAt(row SessionRow, inner, x int) string {
	switch row.Kind {
	case "":
		if row.ChildInput && row.Status == "input" && x >= max(0, inner-4) && x < inner {
			return "child"
		}
	case "heading", "project":
		for _, b := range headingButtons(row, inner) {
			if x >= b.start && x < b.start+headingButtonWidth {
				return b.action
			}
		}
	case "pager":
		for _, b := range historyButtons(row.Pager, inner) {
			if !row.Busy && x >= b.start && x < b.start+b.width {
				return Variant(b.action == HistoryMore, "more", "less")
			}
		}
	}
	return ""
}

func (v *sidebarView) heading(row SessionRow) string {
	buttons := headingButtons(row, v.inner)
	width := v.inner
	if len(buttons) > 0 {
		width = buttons[0].start
	}
	prefix, color := "", v.theme.Accent
	if row.Kind == "project" {
		prefix, color = " ", v.theme.Text
	} else if row.HostHeading {
		prefix = Variant(row.Expanded, "⌄ ", "› ")
	}
	line := paint(fit(prefix+oneLine(row.Name), width), color)
	for _, b := range buttons {
		line += strings.Repeat(" ", b.start-ansi.StringWidth(line)) + paint(" "+b.icon+" ", Variant(row.Hovered, v.theme.Accent, v.theme.Muted))
	}
	return line
}

func (v *sidebarView) historyActions(row SessionRow) string {
	var line strings.Builder
	end := 0
	for _, b := range historyButtons(row.Pager, v.inner) {
		more := b.action == HistoryMore
		label := Variant(more, tr(v.theme, "↓ Load more", "↓ 加载更多"), tr(v.theme, "↑ Show less", "↑ 收起"))
		if ansi.StringWidth(label) > b.width {
			label = Variant(more, tr(v.theme, "↓ More", "↓ 更多"), tr(v.theme, "↑ Less", "↑ 收起"))
		}
		if ansi.StringWidth(label) > b.width {
			label = Variant(more, "↓", "↑")
		}
		if more && row.Busy && !row.Quiet {
			label = fit(tr(v.theme, "Loading…", "加载中…"), b.width)
		}
		pad := b.width - ansi.StringWidth(label)
		left := min(1, pad)
		if !more && row.Pager&HistoryMore != 0 {
			left = pad - left
		}
		label = strings.Repeat(" ", left) + label + strings.Repeat(" ", pad-left)
		color := v.theme.Muted
		if row.Busy && !row.Quiet {
			color = v.theme.Dim
		} else if row.Hover == b.action {
			color = v.theme.Accent
		}
		line.WriteString(strings.Repeat(" ", b.start-end))
		line.WriteString(paint(label, color))
		end = b.start + b.width
	}
	return line.String()
}
