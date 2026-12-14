package render

import (
	"fmt"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

// TodoRows is the list budget, excluding the single-line header.
const TodoRows = 5

func TodoComplete(plan []view.PlanStep) bool {
	for _, step := range plan {
		if step.Status != "completed" {
			return false
		}
	}
	return len(plan) > 0
}

// TodoTitle is "› TODOS n/total goal" collapsed and "⌄ TODOS n/total"
// expanded. n is the 1-based position of the first step in progress, or the
// completed count when none runs; only a collapsed title names that step.
// A fully completed plan collapses to "✓ n/n All done" without an arrow.
func TodoTitle(plan []view.PlanStep, theme config.Theme, width int, expanded bool) string {
	if len(plan) == 0 {
		return ""
	}
	done, current := 0, -1
	for i, step := range plan {
		switch step.Status {
		case "completed":
			done++
		case "in_progress":
			if current < 0 {
				current = i
			}
		}
	}
	if !expanded && done == len(plan) {
		count := fmt.Sprintf("%d/%d", done, len(plan))
		return fit(paint("✓", theme.Success)+" "+paint(count+" "+tr(theme, "All done", "全部完成"), theme.Text), width)
	}
	n := done
	if current >= 0 {
		n = current + 1
	}
	title := paint(Variant(expanded, "⌄", "›"), visualDim(theme)) + " " +
		paint("TODOS", theme.Accent) + " " + paint(fmt.Sprintf("%d/%d", n, len(plan)), theme.Text)
	if !expanded && current >= 0 {
		if goal := oneLine(plan[current].Goal); goal != "" {
			title += " " + paint(goal, theme.Muted)
		}
	}
	return fit(title, width)
}

// TodoRow clips before animating so the sweep crosses the visible numbered
// text, never the marker or scroll gutter.
func TodoRow(plan []view.PlanStep, theme config.Theme, frame, width, offset, visible, row int) string {
	i := offset + row
	scroll := len(plan) > visible && width > 2
	if scroll {
		width -= 2
	}
	text := fit(fmt.Sprintf("%d. %s", i+1, oneLine(plan[i].Goal)), width-2)
	mark := paint("○", visualDim(theme))
	switch plan[i].Status {
	case "completed":
		mark = paint("✓", theme.Success)
		text = paint(text, theme.Muted)
	case "in_progress":
		text = animateTodoText(text, frame)
	default:
		text = paint(text, visualDim(theme))
	}
	line := fit(mark+" "+text, width)
	if scroll {
		return sidebarListScroll(line, width, row, offset, visible, len(plan))
	}
	return line
}
