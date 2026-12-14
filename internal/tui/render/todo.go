package render

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
	"github.com/yaocccc/mogu/internal/view"
)

// Both placements use the same markers and sweep only the current task text.
func todoLine(step view.PlanStep, index, digits int, theme config.Theme, frame, width int) string {
	number := fmt.Sprintf("%*d.", digits, index+1)
	goal := oneLine(step.Goal)
	var line string
	switch step.Status {
	case "in_progress":
		prefix := "○ " + number + " "
		line = paint(prefix, visualDim(theme)) + animateTodoText(fit(goal, width-ansi.StringWidth(prefix)), frame)
	case "pending":
		line = paint("○ "+number+" "+goal, visualDim(theme))
	default:
		done := step.Status == "completed"
		mark := paint(Variant(done, "✓", "○"), Variant(done, theme.Success, theme.Muted))
		line = mark + " " + paint(number, theme.Muted) + " " + paint(goal, Variant(done, theme.Muted, theme.Text))
	}
	return fit(line, width)
}

// FloatingTodo shows the current step with one preceding step for context,
// or the first unfinished step when nothing is running. It does not change
// the user's scroll position in the sidebar.
func FloatingTodo(plan []view.PlanStep, theme config.Theme, width, height, frame int) []string {
	count := min(len(plan), 5, height-2)
	if count <= 0 || width < 20 {
		return nil
	}
	done, focus := 0, len(plan)-1
	for i := len(plan) - 1; i >= 0; i-- {
		switch plan[i].Status {
		case "completed":
			done++
		case "in_progress":
			focus = i
		default:
			if plan[focus].Status != "in_progress" {
				focus = i
			}
		}
	}
	start := min(max(0, focus-1), len(plan)-count)
	if count == 1 {
		start = focus
	}
	digits := len(fmt.Sprint(len(plan)))
	rows := make([]string, count+2)
	for row := range count {
		i := start + row
		line := todoLine(plan[i], i, digits, theme, frame, width-4)
		rows[row+1] = " " + line + strings.Repeat(" ", max(1, width-3-ansi.StringWidth(line)))
	}
	title := fit(fmt.Sprintf("Todo %d/%d", done, len(plan)), width-5)
	return frames.Outline("popup", rows, width, true, title, theme)
}
