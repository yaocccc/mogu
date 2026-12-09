package render

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

const genericOutputRows = 8

func genericTool(name string, tools ...*ToolViews) bool {
	switch visualName(name) {
	case "read", "bash", "shell", "powershell", "edit", "write", "codemode":
		return false
	default:
		return !extensionPolicy(name, firstTools(tools)).Specialized
	}
}

func genericToolRows(item view.Item, theme config.Theme, width int) []string {
	var rows []string
	if args, valid := visualJSON(item.Arguments); !valid {
		rows = append(rows, fit(paint(tr(theme, "Parameters unavailable", "参数不可用"), theme.Warning), width))
	} else if args != nil {
		// Reuse the safe field renderer, then collapse parameters to one dim line.
		// It omits binary image payloads and does not dump raw protocol JSON.
		params := toolVisual{theme: config.Theme{}, width: max(80, width)}
		params.structured(args, 0, "")
		var fields []string
		for _, row := range params.rows {
			if text := strings.TrimSpace(ansi.Strip(row)); text != "" {
				fields = append(fields, text)
			}
		}
		if len(fields) > 0 {
			rows = append(rows, fit(paint("("+strings.Join(fields, " · ")+")", visualDim(theme)), width))
		}
	}
	output := toolVisual{theme: theme, width: width}
	if item.Text != "" {
		if value, valid := visualJSON([]byte(item.Text)); valid {
			output.structured(value, 0, "")
		} else {
			output.literal(item.Text)
		}
	} else if item.Running {
		output.line(tr(theme, "Waiting for output…", "等待输出…"), theme.Warning)
	} else if item.HasResult {
		output.line(tr(theme, "(empty result)", "（结果为空）"), visualDim(theme))
	} else {
		output.line(tr(theme, "No result recorded", "没有记录结果"), visualDim(theme))
	}
	if item.Error {
		rows = append(rows, fit(paint(tr(theme, "Failed", "失败"), theme.Error), width))
	}
	if len(rows) > 0 {
		rows = append(rows, "")
	}
	rows = append(rows, output.rows[:min(len(output.rows), genericOutputRows)]...)
	if len(output.rows) > genericOutputRows {
		rows = append(rows, fit(paint(tr(theme, "… (truncated)", "…（已截断）"), theme.Muted), width))
	}
	return rows
}
