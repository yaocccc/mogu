package tooldetail

import (
	"fmt"
	"strings"

	"github.com/yaocccc/mogu/internal/tui/render/tooldata"
	"github.com/yaocccc/mogu/internal/view"
)

func (v *renderer) edit(item view.Item, args, details map[string]any) {
	path := stringField(args, "path", "file_path", "filePath", "filename")
	v.line(v.tr("File · ", "文件 · ")+path, v.theme.Muted)
	diff := stringField(details, "diff", "patch")
	if diff != "" {
		if !item.HasResult || item.Running {
			v.line(v.tr("◌ Diff · completion not confirmed", "◌ 差异 · 尚未确认完成"), v.theme.Warning)
		} else {
			v.line(v.tr("✓ Changes recorded", "✓ 已记录修改"), v.theme.Success)
		}
		added, removed := v.hooks.DiffCounts(diff)
		v.heading(fmt.Sprintf(v.tr("Diff · +%d −%d", "差异 · +%d −%d"), added, removed))
		v.line(strings.Repeat("─", v.width), v.theme.Muted)
		v.editDiff(diff)
		for _, key := range []string{"diff", "patch"} {
			if details[key] == diff {
				delete(details, key)
			}
		}
	} else {
		v.line(v.tr("Replacement preview · not a recorded diff", "替换预览 · 不是已记录的差异"), v.theme.Warning)
		edits := tooldata.EditArguments(args)
		if len(edits) > 0 {
			v.line(v.tr("Line numbers are relative to each replacement", "行号相对于每处替换"), v.theme.Muted)
		}
		for i, edit := range edits {
			oldText, newText := stringField(edit, "oldText"), stringField(edit, "newText")
			v.heading(fmt.Sprintf(v.tr("Replacement %d", "替换 %d"), i+1))
			v.line(fmt.Sprintf(v.tr("− old · %d source lines", "− 原文 · %d 行"), tooldata.SourceLineCount(oldText)), v.theme.Error)
			v.editSource(oldText, path, v.theme.Error)
			v.line(fmt.Sprintf(v.tr("+ new · %d source lines", "+ 新文 · %d 行"), tooldata.SourceLineCount(newText)), v.theme.Success)
			v.editSource(newText, path, v.theme.Success)
		}
		if len(edits) == 0 {
			v.line(v.tr("(waiting for changes)", "（等待修改）"), v.theme.Muted)
		}
	}
	v.output(item.Text)
}

// Narrow inspectors keep a unified diff. The rail mirrors the transcript's
// split-diff panels; supplied source numbers and hunk headers remain intact.
func (v *renderer) editDiff(diff string) {
	if v.width < 10 {
		v.rows = append(v.rows, v.hooks.DiffRows(diff, v.width, v.theme)...)
		return
	}
	inHunk := false
	for _, sourceLine := range strings.Split(v.hooks.Clean(diff), "\n") {
		if strings.HasPrefix(sourceLine, "diff ") {
			inHunk = false
		}
		if strings.HasPrefix(sourceLine, "@@") {
			inHunk = true
		}
		color, railColor, rail := v.theme.Text, v.theme.Muted, "│ "
		switch {
		case (!inHunk && (strings.HasPrefix(sourceLine, "--- ") || strings.HasPrefix(sourceLine, "+++ "))) || strings.HasPrefix(sourceLine, "@@") || strings.HasPrefix(sourceLine, "diff "):
			color, railColor = v.theme.Accent, v.theme.Accent
		case strings.HasPrefix(sourceLine, "-"):
			color, railColor = v.theme.Error, v.theme.Error
		case strings.HasPrefix(sourceLine, "+"):
			color, railColor = v.theme.Success, v.theme.Success
		case strings.TrimSpace(sourceLine) == "...":
			color = v.theme.Muted
		}
		prefix := strings.Join(v.hooks.Line(rail, railColor, 2), "")
		// Wrap each logical line with its own rail color, including continuations.
		for _, row := range v.hooks.Line(sourceLine, color, v.width-2) {
			v.rows = append(v.rows, prefix+row)
		}
	}
}

func (v *renderer) editSource(source, path, color string) {
	if v.width < 10 || source == "" {
		v.code(source, path, "", 1)
		return
	}
	rail := strings.Join(v.hooks.Line("▌ ", color, 2), "")
	for _, row := range v.hooks.CodeRows(source, path, "", 1, v.width-2, v.theme) {
		v.rows = append(v.rows, rail+row)
	}
}

// Preview counts describe source snippets, not a confirmed file diff.
