// Ported from pi-goui internal/extensions/toolrender/cards/question.go.

package cards

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/toolviews/detail"
	"github.com/yaocccc/mogu/internal/view"
)

// A card suppresses empty labels; the full inspector retains them.
func questionStrings(value any) []string {
	return slices.DeleteFunc(detail.QuestionStrings(value), func(s string) bool { return s == "" })
}

func (r *Renderer) QuestionRows(item view.Item, theme config.Theme, width int) []string {
	width = max(1, min(width, 76))
	args, details := r.Map(item.Arguments), r.Map(item.Details)
	prompts, _ := args["questions"].([]any)
	answers, _ := details["questions"].([]any)
	count := max(len(prompts), len(answers))
	grouped := count > 0
	if !grouped {
		prompts, answers = []any{args}, []any{details}
		count = 1
	}
	// "用户取消" is the extension's result text (data), matched as-is.
	cancelled := details["cancelled"] == true || strings.HasPrefix(strings.TrimSpace(item.Text), "用户取消")
	var rows []string
	line := func(marker, text, color string) {
		indent := len([]rune(marker)) + 1
		if width <= indent {
			rows = append(rows, r.Wrap(r.Paint(r.Clean(text), color), width)...)
			return
		}
		for i, row := range r.Wrap(r.Paint(r.Clean(text), color), width-indent) {
			prefix := strings.Repeat(" ", indent)
			if i == 0 {
				prefix = r.Paint(marker, color) + " "
			}
			rows = append(rows, prefix+row)
		}
	}
	if cancelled {
		line("■", tr(theme, "Cancelled", "已取消"), theme.Warning)
	}
	if item.Error {
		line("✗", cmp.Or(item.Text, tr(theme, "Question failed", "提问失败")), theme.Error)
	}
	renderedAnswer := false
	for index := range count {
		prompt, answer := detail.QuestionPair(prompts, answers, index)
		q := map[string]any{}
		maps.Copy(q, workerMap(prompt))
		maps.Copy(q, workerMap(answer))
		if index > 0 {
			rows = append(rows, "")
		}
		title := cmp.Or(r.String(q, "question"), tr(theme, "Question", "问题"))
		if grouped {
			title = fmt.Sprintf("%d. %s", index+1, title)
		}
		if q["multiSelect"] == true {
			title += tr(theme, " (multiple choice)", "（多选）")
		}
		line("◦", title, theme.Text)
		selected := questionStrings(q["answer"])
		// Older records may have a structured result but no native details.
		if !grouped && q["answer"] == nil && len(details) == 0 {
			result := r.Map([]byte(item.Text))
			selected = questionStrings(result["answer"])
			if len(selected) == 0 {
				selected = questionStrings(result["value"])
			}
		}
		if cancelled || item.Error {
			selected = nil
		}
		options := questionStrings(q["options"])
		chosen := detail.AnswerChoices(q, selected)
		for _, option := range options {
			marker, color := "○", theme.Muted
			if chosen[option] {
				marker, color = "✓", theme.Success
				delete(chosen, option)
			}
			line("  "+marker, option, color)
		}
		// Iterate in answer order, not map order, and never duplicate selections.
		for _, answer := range selected {
			if _, remaining := chosen[answer]; remaining {
				line("  ✓", tr(theme, "Custom: ", "自定义：")+answer, theme.Success)
				delete(chosen, answer)
			}
		}
		if len(selected) > 0 {
			renderedAnswer = true
		}
		if !cancelled && !item.Error && len(selected) == 0 && (item.Running || !item.HasResult || q["answer"] == nil && len(details) > 0) {
			line("  ⋯", tr(theme, "Waiting for answer", "等待回答"), theme.Muted)
		}
	}
	if !renderedAnswer && !cancelled && !item.Error && item.HasResult && item.Text != "" && len(details) == 0 {
		rows = append(rows, "")
		line("•", item.Text, theme.Text)
	}
	return rows
}
