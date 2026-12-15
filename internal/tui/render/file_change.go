package render

import (
	"fmt"
	"strings"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render/tooldata"
	"github.com/yaocccc/mogu/internal/view"
)

func fileChangeRows(item view.Item, theme config.Theme, width int) []string {
	v := toolVisual{theme: theme, width: max(width, 1)}
	details := visualMap(item.Details)
	color := theme.Muted
	if item.Error {
		color = theme.Error
	} else if item.HasResult && !item.Running {
		color = theme.Success
	}
	v.line(tooldata.FileStatus(item, details, theme.Language), color)
	files := tooldata.FileChanges(item.Arguments)
	if details["deferred"] == true {
		v.line(tr(theme, "Large patch · available in history", "大补丁 · 完整差异稍后从历史加载"), theme.Muted)
	} else if len(files) == 0 {
		v.line(tr(theme, "No file details recorded", "未记录文件明细"), theme.Muted)
	}
	const maxFiles, maxLines = 4, 8
	for _, c := range files[:min(len(files), maxFiles)] {
		name, diff := c.Heading(theme.Language)
		v.line(name, theme.Accent)
		if diff == "" || item.Error {
			continue
		}
		rows := strings.SplitN(diff, "\n", maxLines+1)
		v.rows = append(v.rows, changeGrid(strings.Join(rows[:min(len(rows), maxLines)], "\n"), c.Path, v.width, theme, false)...)
		if len(rows) > maxLines {
			v.line("…", theme.Muted)
		}
	}
	if n := len(files) - maxFiles; n > 0 {
		v.line(fmt.Sprintf(tr(theme, "… %d more files", "… 另有 %d 个文件"), n), theme.Muted)
	}
	if details["summary"] != true && item.Text != "" {
		lines := strings.SplitN(item.Text, "\n", maxLines+1)
		for _, row := range lines[:min(len(lines), maxLines)] {
			v.rows = append(v.rows, paint(fit(oneLine(row), v.width), color))
		}
		if len(lines) > maxLines {
			v.line("…", theme.Muted)
		}
	}
	return v.rows
}
