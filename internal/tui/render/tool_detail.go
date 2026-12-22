package render

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

type toolDetailRenderer struct {
	theme config.Theme
	width int
	rows  []string
}

func nativeToolRows(item view.Item, theme config.Theme, width int) []string {
	v := toolDetailRenderer{theme: theme, width: max(1, width)}
	v.tool(item)
	return v.rows
}

func (v *toolDetailRenderer) tr(en, zh string) string { return tr(v.theme, en, zh) }
func (v *toolDetailRenderer) heading(text string)     { v.line(text, v.theme.Accent) }

func (v *toolDetailRenderer) line(text, color string) {
	// Style source lines separately: multiline styling pads short rows.
	for line := range strings.SplitSeq(cleanCode(text), "\n") {
		v.rows = append(v.rows, visualWrap(paint(line, color), v.width)...)
	}
}

func (v *toolDetailRenderer) code(source, path, language string, start int) {
	v.rows = append(v.rows, codeRows(source, path, language, start, v.width, v.theme)...)
}

func (v *toolDetailRenderer) output(text string) {
	if text != "" {
		v.heading(v.tr("Output", "输出"))
		v.line(text, v.theme.Text)
	}
}

func (v *toolDetailRenderer) scalar(value any) string {
	return formatScalar(value, v.tr("yes", "是"), v.tr("no", "否"))
}

func (v *toolDetailRenderer) value(value any, indent string) {
	v.fields(value, indent, false, "")
}

// Unknown fields stay visible, recursively, with no row/depth/array caps.
// Generic parameters and output keep JSON primitive spellings and put
// multiline strings on their own rows; extension views use localized scalars.
func (v *toolDetailRenderer) fields(value any, indent string, raw bool, override string) {
	// Synthetic indentation must not fill a narrow row by itself.
	indent = indent[:min(len(indent), max(0, v.width-8))]
	line := func(s, color string) { v.line(s, cmp.Or(override, color)) }
	field := func(child any, label, prefix, color string) {
		switch child.(type) {
		case map[string]any, []any:
			line(indent+label, color)
			v.fields(child, indent+"  ", raw, override)
		default:
			if !raw {
				line(indent+prefix+v.scalar(child), v.theme.Text)
				return
			}
			text, c := v.genericScalar(child)
			if strings.Contains(text, "\n") {
				line(indent+label, v.theme.Muted)
				line(text, c)
			} else {
				line(indent+prefix+text, c)
			}
		}
	}
	switch x := value.(type) {
	case map[string]any:
		if len(x) == 0 {
			line(indent+"{}", v.theme.Muted)
		}
		for _, key := range sortedKeys(x) {
			field(x[key], key, key+": ", v.theme.Accent)
		}
	case []any:
		if len(x) == 0 {
			line(indent+"[]", v.theme.Muted)
		}
		for i, child := range x {
			field(child, fmt.Sprintf("#%d", i+1), "• ", v.theme.Muted)
		}
	default:
		if raw {
			line(v.genericScalar(x))
		} else {
			line(indent+v.scalar(x), v.theme.Text)
		}
	}
}

func (v *toolDetailRenderer) field(m map[string]any, key, label string) {
	if value, ok := m[key]; ok {
		v.heading(label)
		v.value(value, "")
		delete(m, key)
	}
}

// Invocation parameters already shown as source are omitted exactly once.
func (v *toolDetailRenderer) parameters(params map[string]any, source string, keys ...string) {
	for _, key := range keys {
		if value, ok := params[key].(string); ok && value == source {
			delete(params, key)
			break
		}
	}
	if len(params) > 0 {
		v.line(v.tr("Parameters", "参数"), v.theme.Muted)
		v.value(params, "")
	}
}

func (v *toolDetailRenderer) commandOutput(item view.Item, output string) {
	switch {
	case output != "":
		v.output(output)
	case item.Running || !item.HasResult:
		v.line(v.tr("(waiting for output)", "（等待输出）"), v.theme.Muted)
	default:
		v.line(v.tr("(no output)", "（无输出）"), v.theme.Muted)
	}
}

func (v *toolDetailRenderer) tool(item view.Item) {
	name := toolShortName(item.ToolName)
	generic := item.Display != nil && item.Display.GenericDetail
	if generic {
		// The projection explicitly requests native fields, even for a
		// name that would otherwise consume them in a specialized view.
		name = ""
	}
	// Decode once into call-local storage. Keep the original shape even
	// after tool-specific views consume their recognized fields.
	value, valid := decodeToolJSON(item.Details)
	details, object := value.(map[string]any)
	empty := valid && (value == nil || object && len(details) == 0)
	command := name == "bash" || name == "shell" || name == "powershell"
	switch {
	case name == "filechange":
		v.fileChange(item, details)
	case item.Error:
		if generic {
			v.genericParameters(item.Arguments)
		}
		v.line(v.tr("Tool failed", "工具失败"), v.theme.Error)
		v.line(item.Text, v.theme.Error)
		if command {
			v.commandInvocation(item, decodeToolMap(item.Arguments))
			v.commandExit(details)
		}
	case command:
		v.bash(item, decodeToolMap(item.Arguments), details)
	case name == "read":
		v.read(item, decodeToolMap(item.Arguments), details)
	case name == "write":
		v.write(item, decodeToolMap(item.Arguments))
	case name == "edit":
		v.edit(item, decodeToolMap(item.Arguments), details)
	case name == "codemode":
		v.codemode(item, decodeToolMap(item.Arguments), details)
	default:
		v.generic(item, details, empty)
	}
	if len(details) > 0 {
		v.heading(v.tr("Details", "详情"))
		v.value(details, "")
	} else if !object && len(item.Details) > 0 && string(item.Details) != "null" {
		v.heading(v.tr("Details", "详情"))
		if valid {
			v.value(value, "")
		} else {
			v.line(string(item.Details), v.theme.Text)
		}
	}
	for i := range item.Images {
		v.line(fmt.Sprintf(v.tr("[image attachment %d · open from transcript]", "[图片附件 %d · 请在对话中打开]"), i+1), v.theme.Muted)
	}
	if len(v.rows) == 0 {
		v.line(v.tr("(waiting for result)", "（等待结果）"), v.theme.Muted)
	}
}

func (v *toolDetailRenderer) bash(item view.Item, args, details map[string]any) {
	command := v.commandInvocation(item, args)
	if command {
		switch {
		case item.Running:
			v.line(v.tr("⋯ Running…", "⋯ 运行中…"), v.theme.Warning)
		case item.HasResult:
			v.line(v.tr("■ Finished", "■ 已结束"), v.theme.Muted)
		default:
			v.line(v.tr("○ Preparing command", "○ 正在准备命令"), v.theme.Muted)
		}
	}
	v.commandExit(details)
	if command || item.Text != "" {
		v.commandOutput(item, item.Text)
	}
}

func (v *toolDetailRenderer) commandInvocation(item view.Item, args map[string]any) bool {
	command := toolStringField(args, "command", "cmd", "script")
	language, prompt := "bash", "$"
	if toolShortName(item.ToolName) == "powershell" {
		language, prompt = "powershell", "PS>"
	}
	if command != "" {
		v.line(prompt+" "+v.tr("Command", "命令"), v.theme.Accent)
		v.code(command, "", language, 1)
	}
	v.parameters(args, command, "command", "cmd", "script")
	return command != ""
}

func (v *toolDetailRenderer) commandExit(details map[string]any) {
	value, ok := details["exitCode"]
	if !ok {
		return
	}
	color, mark := v.theme.Muted, "○"
	if number, ok := value.(json.Number); ok {
		if n, err := number.Int64(); err == nil {
			color, mark = v.theme.Success, "✓"
			if n != 0 {
				color, mark = v.theme.Error, "✗"
			}
		}
	}
	switch value.(type) {
	case map[string]any, []any:
		v.heading(v.tr("Exit code", "退出码"))
		v.value(value, "")
	default:
		v.line(strings.Join([]string{mark, v.tr("Exit code", "退出码") + " ·", v.scalar(value)}, " "), color)
	}
	delete(details, "exitCode")
}

func (v *toolDetailRenderer) read(item view.Item, args, details map[string]any) {
	path := toolPath(args)
	start := max(1, toolIntField(args, "offset", 1))
	v.line(fmt.Sprintf(v.tr("File · %s · from line %d", "文件 · %s · 从第 %d 行"), path, start), v.theme.Muted)
	if isReadImageText(item.Text) {
		v.heading(v.tr("Image attachment", "图片附件"))
		v.line(item.Text, v.theme.Text)
		return
	}
	if item.Text != "" {
		source, note := readSource(item.Text, details)
		if source != "" {
			lines := sourceLineCount(source)
			v.line(fmt.Sprintf(v.tr("Content · Lines %d–%d · %d B received", "内容 · 第 %d–%d 行 · 已接收 %d B"), start, start+lines-1, len(source)), v.theme.Muted)
			v.line(strings.Repeat("─", v.width), v.theme.Muted)
			v.code(source, path, "", start)
		}
		if note != "" {
			v.heading(v.tr("Read notice", "读取提示"))
			v.line(note, v.theme.Warning)
		}
		// The read API repeats the visible source inside truncation.
		if trunc, ok := details["truncation"].(map[string]any); ok {
			if saved, ok := trunc["content"].(string); ok && saved == source {
				delete(trunc, "content")
			}
			if len(trunc) == 0 {
				delete(details, "truncation")
			}
		}
	} else if len(item.Images) == 0 {
		if item.HasResult && !item.Running {
			v.line(v.tr("(empty result)", "（结果为空）"), v.theme.Muted)
		} else {
			v.line(v.tr("(waiting for result)", "（等待结果）"), v.theme.Muted)
		}
	}
}

func (v *toolDetailRenderer) fileChange(item view.Item, details map[string]any) {
	status, color := fileChangeStatus(item, details, v.theme)
	v.line(status, color)
	files := decodeFileChanges(item.Arguments)
	if details["deferred"] == true {
		v.line(v.tr("Large patch · available in history", "大补丁 · 完整差异稍后从历史加载"), v.theme.Muted)
	} else if files == nil {
		v.genericParameters(item.Arguments)
	} else if len(files) == 0 {
		v.line(v.tr("No file details recorded", "未记录文件明细"), v.theme.Muted)
	}
	for _, c := range files {
		heading, diff := c.Heading(v.theme.Language)
		v.heading(heading)
		if diff != "" {
			v.editDiff(diff)
		}
	}
	if details["summary"] != true {
		v.output(item.Text)
	}
	for _, key := range []string{"status", "summary", "deferred"} {
		delete(details, key)
	}
}

func (v *toolDetailRenderer) edit(item view.Item, args, details map[string]any) {
	path := toolPath(args)
	v.line(v.tr("File · ", "文件 · ")+path, v.theme.Muted)
	diff := toolStringField(details, "diff", "patch")
	if diff != "" {
		if !item.HasResult || item.Running {
			v.line(v.tr("◌ Diff · completion not confirmed", "◌ 差异 · 尚未确认完成"), v.theme.Warning)
		} else {
			v.line(v.tr("✓ Changes recorded", "✓ 已记录修改"), v.theme.Success)
		}
		added, removed := diffCounts(diff)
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
		edits := editArguments(args)
		if len(edits) > 0 {
			v.line(v.tr("Line numbers are relative to each replacement", "行号相对于每处替换"), v.theme.Muted)
		}
		for i, edit := range edits {
			oldText, newText := toolStringField(edit, "oldText"), toolStringField(edit, "newText")
			v.heading(fmt.Sprintf(v.tr("Replacement %d", "替换 %d"), i+1))
			v.line(fmt.Sprintf(v.tr("− old · %d source lines", "− 原文 · %d 行"), sourceLineCount(oldText)), v.theme.Error)
			v.editSource(oldText, path, v.theme.Error)
			v.line(fmt.Sprintf(v.tr("+ new · %d source lines", "+ 新文 · %d 行"), sourceLineCount(newText)), v.theme.Success)
			v.editSource(newText, path, v.theme.Success)
		}
		if len(edits) == 0 {
			v.line(v.tr("(waiting for changes)", "（等待修改）"), v.theme.Muted)
		}
	}
	v.output(item.Text)
}

func (v *toolDetailRenderer) editDiff(diff string) {
	if v.width < 10 {
		v.rows = append(v.rows, diffRows(diff, v.width, v.theme)...)
		return
	}
	for kind, sourceLine := range diffLines(Clean(diff)) {
		color, railColor := diffLineColors(kind, v.theme, v.theme.Muted)
		prefix := paint("│ ", railColor)
		for _, row := range visualWrap(paint(cleanCode(sourceLine), color), v.width-2) {
			v.rows = append(v.rows, prefix+row)
		}
	}
}

func (v *toolDetailRenderer) editSource(source, path, color string) {
	if v.width < 10 || source == "" {
		v.code(source, path, "", 1)
		return
	}
	rail := paint("▌ ", color)
	for _, row := range codeRows(source, path, "", 1, v.width-2, v.theme) {
		v.rows = append(v.rows, rail+row)
	}
}

func (v *toolDetailRenderer) write(item view.Item, args map[string]any) {
	path := toolPath(args)
	writing, marker, color := true, "◌", v.theme.Warning
	state := v.tr("writing", "写入中")
	if item.HasResult && !item.Running {
		writing, marker, color = false, "✓", v.theme.Success
		state = v.tr("written", "已写入")
	}
	v.line(marker+" "+state+" "+path, color)
	if content, ok := args["content"].(string); ok {
		lines := sourceLineCount(content)
		qualifier := ""
		if writing {
			qualifier = " · " + v.tr("preview", "预览")
		}
		v.line(fmt.Sprintf(v.tr("Content · %d lines · %d B%s", "内容 · %d 行 · %d B%s"), lines, len(content), qualifier), v.theme.Muted)
		v.line(strings.Repeat("─", v.width), v.theme.Muted)
		v.editSource(content, path, color)
	} else {
		v.line(v.tr("(waiting for content)", "（等待内容）"), v.theme.Muted)
	}
	v.output(item.Text)
}

func (v *toolDetailRenderer) codemode(item view.Item, args, details map[string]any) {
	code := toolStringField(args, "code", "script")
	if code != "" {
		v.heading("› " + v.tr("Script", "脚本"))
		v.code(code, "", "javascript", 1)
	}
	v.parameters(args, code, "code", "script")
	output, state, seconds := scriptOutput(item.Text)
	switch {
	case item.Running:
		v.line(v.tr("⋯ Running script…", "⋯ 脚本运行中…"), v.theme.Warning)
	case state == "failed":
		v.line(v.tr("✗ Script failed", "✗ 脚本失败"), v.theme.Error)
	case state == "completed":
		v.line(v.tr("✓ Script completed", "✓ 脚本已完成"), v.theme.Success)
	case item.HasResult:
		v.line(v.tr("■ Script finished", "■ 脚本已结束"), v.theme.Muted)
	default:
		v.line(v.tr("○ Preparing script", "○ 正在准备脚本"), v.theme.Muted)
	}
	if seconds != "" {
		v.line(fmt.Sprintf(v.tr("Wall time · %s seconds", "耗时 · %s 秒"), seconds), v.theme.Muted)
	}
	v.calls(details)
	v.commandOutput(item, output)
}

func (v *toolDetailRenderer) calls(details map[string]any) {
	calls, ok := details["calls"].([]any)
	if !ok {
		return
	}
	v.heading(fmt.Sprintf(v.tr("Tool calls · %d", "工具调用 · %d"), len(calls)))
	for i, value := range calls {
		call, ok := value.(map[string]any)
		if !ok {
			v.value(value, "")
			continue
		}
		title := fmt.Sprintf("#%d · %s", i+1, toolStringField(call, "name"))
		if _, ok := call["name"].(string); ok {
			delete(call, "name")
		}
		if status, ok := call["status"].(string); ok {
			icon, color := "○", v.theme.Muted
			switch status {
			case "ok", "completed":
				icon, color = "✓", v.theme.Success
			case "running":
				icon, color = "⋯", v.theme.Warning
			case "error", "failed":
				icon, color = "✗", v.theme.Error
			case "cancelled":
				icon = "⊘"
			}
			v.line(title+" · "+icon+" "+status, color)
			delete(call, "status")
		} else {
			v.heading(title)
			v.field(call, "status", v.tr("Status", "状态"))
		}
		if duration, ok := call["durationMs"].(json.Number); ok {
			v.line("durationMs: "+duration.String()+" ms", v.theme.Muted)
			delete(call, "durationMs")
		}
		if cost, ok := call["cost"].(json.Number); ok {
			v.line("cost: $"+cost.String(), v.theme.Muted)
			delete(call, "cost")
		}
		v.callValue(call, "args", v.tr("Arguments", "调用参数"))
		if failure, ok := call["error"].(string); ok {
			v.line(v.tr("Error", "错误"), v.theme.Error)
			v.line(failure, v.theme.Error)
			delete(call, "error")
		} else {
			v.field(call, "error", v.tr("Error", "错误"))
		}
		v.callValue(call, "result", v.tr("Result", "结果"))
		if len(call) > 0 {
			v.value(call, "")
		}
	}
	delete(details, "calls")
}

func (v *toolDetailRenderer) callValue(call map[string]any, key, label string) {
	if text, ok := call[key].(string); ok {
		if decoded, valid := decodeNestedJSON(text); valid {
			call[key] = decoded
		}
	}
	v.field(call, key, label)
}

func (v *toolDetailRenderer) generic(item view.Item, details map[string]any, empty bool) {
	v.genericParameters(item.Arguments)
	if item.Running {
		v.line(v.tr("● Running", "● 运行中"), v.theme.Warning)
	}
	if strings.TrimSpace(item.Text) != "" {
		if value, ok := decodeToolText(item.Text); ok {
			v.genericShape(value)
			v.heading(v.tr("Result", "结果"))
			v.fields(value, "", true, "")
			var resultJSON, detailsJSON bytes.Buffer
			if object, ok := value.(map[string]any); ok && len(object) > 0 && len(details) > 0 &&
				json.Compact(&resultJSON, []byte(item.Text)) == nil && json.Compact(&detailsJSON, item.Details) == nil &&
				bytes.Equal(resultJSON.Bytes(), detailsJSON.Bytes()) {
				clear(details)
			}
			return
		}
	}
	if item.Text != "" {
		v.output(item.Text)
	} else if item.Running {
		v.line(v.tr("Waiting for output…", "等待输出…"), v.theme.Muted)
	} else if len(details) == 0 && empty && len(item.Images) == 0 {
		if item.HasResult {
			v.line(v.tr("(empty result)", "（结果为空）"), v.theme.Muted)
		} else {
			v.line(v.tr("No result recorded", "没有记录结果"), v.theme.Muted)
		}
	}
}

func (v *toolDetailRenderer) genericParameters(raw json.RawMessage) {
	value, valid := decodeToolJSON(raw)
	if !valid {
		v.line(v.tr("Parameters unavailable · incomplete or invalid payload", "参数不可用 · 数据不完整或无效"), v.theme.Warning)
		v.line(string(raw), v.theme.Muted)
		return
	}
	if value == nil {
		return
	}
	if object, ok := value.(map[string]any); ok && len(object) == 0 {
		return
	}
	v.line(v.tr("Parameters", "参数"), v.theme.Muted)
	v.fields(value, "", true, v.theme.Muted)
}

func (v *toolDetailRenderer) genericShape(value any) {
	switch x := value.(type) {
	case map[string]any:
		v.line(fmt.Sprintf(v.tr("Object · %d fields", "对象 · %d 个字段"), len(x)), v.theme.Muted)
	case []any:
		v.line(fmt.Sprintf(v.tr("List · %d items", "列表 · %d 项"), len(x)), v.theme.Muted)
	}
}

func (v *toolDetailRenderer) genericScalar(value any) (string, string) {
	switch x := value.(type) {
	case nil:
		return "null", v.theme.Muted
	case bool:
		return fmt.Sprint(x), v.theme.Muted
	case json.Number:
		return string(x), v.theme.Accent
	default:
		return v.scalar(value), v.theme.Text
	}
}
