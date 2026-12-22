package render

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// HistoryAction identifies a Recents control. HistoryActions combines these flags.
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

// HistoryActionAt tests a content-relative column on HistoryActionRow.
func HistoryActionAt(ctx SidebarContext, inner, x int) HistoryAction {
	if !ctx.HistoryBusy {
		for _, b := range historyButtons(ctx.HistoryActions, inner) {
			if x >= b.start && x < b.start+b.width {
				return b.action
			}
		}
	}
	return 0
}

func (v *sidebarView) historyActions() string {
	var line strings.Builder
	end := 0
	for _, b := range historyButtons(v.ctx.HistoryActions, v.inner) {
		more := b.action == HistoryMore
		label := Variant(more, tr(v.theme, "↓ Load more", "↓ 加载更多"), tr(v.theme, "↑ Show less", "↑ 收起"))
		if ansi.StringWidth(label) > b.width {
			label = Variant(more, tr(v.theme, "↓ More", "↓ 更多"), tr(v.theme, "↑ Less", "↑ 收起"))
		}
		if ansi.StringWidth(label) > b.width {
			label = Variant(more, "↓", "↑")
		}
		if more && v.ctx.HistoryBusy {
			label = fit(tr(v.theme, "Loading…", "加载中…"), b.width)
		}
		pad := b.width - ansi.StringWidth(label)
		left := min(1, pad)
		if !more && v.ctx.HistoryActions&HistoryMore != 0 {
			left = pad - left
		}
		label = strings.Repeat(" ", left) + label + strings.Repeat(" ", pad-left)
		color := v.theme.Muted
		focused := !v.ctx.HistoryBusy && v.ctx.HistoryHover == b.action
		if v.ctx.HistoryBusy {
			color = v.theme.Dim
		} else if focused {
			color = v.theme.Accent
		}
		line.WriteString(strings.Repeat(" ", b.start-end))
		line.WriteString(paint(label, color))
		end = b.start + b.width
	}
	return line.String()
}
