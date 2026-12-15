package render

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render/tooldata"
	"github.com/yaocccc/mogu/internal/view"
)

var visualJSON = tooldata.DecodeJSON
var visualMap = tooldata.DecodeMap
var visualString = tooldata.StringField
var visualInt = tooldata.IntField
var visualName = tooldata.ToolName

func visualLabel(key string) string {
	var b strings.Builder
	for i, r := range key {
		if r == '_' || r == '-' {
			b.WriteByte(' ')
			continue
		}
		if i > 0 && unicode.IsUpper(r) {
			b.WriteByte(' ')
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	label := strings.TrimSpace(b.String())
	if label == "" {
		return "Field"
	}
	r := []rune(label)
	r[0] = unicode.ToUpper(r[0])
	return Clean(string(r))
}
func visualScalar(v any) string {
	return tooldata.Scalar(v, Clean, "yes", "no")
}

type toolVisual struct {
	theme config.Theme
	width int
	rows  []string
}

func (v *toolVisual) line(text, color string) {
	v.rows = append(v.rows, visualWrap(paint(Clean(text), color), v.width)...)
}
func (v *toolVisual) heading(s string) {
	if len(v.rows) > 0 && v.rows[len(v.rows)-1] != "" {
		v.rows = append(v.rows, "")
	}
	v.line(s, v.theme.Muted)
}
func (v *toolVisual) source(s, path, language string, start int) {
	v.rows = append(v.rows, codeRows(s, path, language, start, v.width, v.theme)...)
}
func (v *toolVisual) literal(s string) { v.rows = append(v.rows, visualWrap(cleanCode(s), v.width)...) }
func (v *toolVisual) structured(value any, depth int, label string) {
	indent := strings.Repeat(" ", min(depth*2, max(0, v.width/4)))
	switch x := value.(type) {
	case map[string]any:
		if label != "" {
			v.line(indent+visualLabel(label), v.theme.Accent)
		}
		if len(x) == 0 {
			v.line(indent+"(no fields)", visualDim(v.theme))
			return
		}
		// Image payloads are binary attachments, not useful text or source code.
		mimeType := visualString(x, "mimeType", "mime_type")
		_, hasData := x["data"]
		imagePayload := strings.HasPrefix(mimeType, "image/") && hasData
		if imagePayload {
			v.line(indent+"Image attachment · "+mimeType+" · binary data retained in history", v.theme.Accent)
		}
		path := tooldata.Path(x)
		for _, key := range tooldata.Keys(x) {
			if imagePayload && (key == "data" || key == "mimeType" || key == "mime_type") {
				continue
			}
			child := x[key]
			s, isString := child.(string)
			if isString && (key == "code" || key == "command" || (key == "content" && path != "")) {
				v.line(indent+visualLabel(key), v.theme.Muted)
				language := map[string]string{"code": "javascript", "command": "bash"}[key]
				v.source(s, path, language, 1)
				continue
			}
			v.structured(child, depth+1, key)
		}
	case []any:
		if label != "" {
			v.line(indent+fmt.Sprintf("%s · %d item(s)", visualLabel(label), len(x)), v.theme.Accent)
		}
		if len(x) == 0 {
			v.line(indent+"(empty list)", visualDim(v.theme))
		}
		if v.table(x, indent) {
			return
		}
		for i, child := range x {
			v.structured(child, depth+1, fmt.Sprintf("%d", i+1))
		}
	default:
		text, isString := value.(string)
		if !isString {
			text = visualScalar(value)
		} else {
			if nested, ok := tooldata.NestedJSON(text); ok {
				v.structured(nested, depth, label)
				return
			}
			if strings.Contains(text, "\n") {
				if label != "" {
					v.line(indent+visualLabel(label), v.theme.Muted)
				}
				for row := range strings.SplitSeq(cleanCode(text), "\n") {
					v.line(indent+row, v.theme.Text)
				}
				return
			}
		}
		if label != "" {
			indent += visualLabel(label) + ": "
		}
		v.line(indent+text, v.theme.Text)
	}
}

func (v *toolVisual) output(text string) {
	if value, ok := visualJSON([]byte(text)); ok {
		v.structured(value, 0, "")
	} else {
		v.literal(text)
	}
}

func (v *toolVisual) result(item view.Item) {
	title := tr(v.theme, "Result", "结果")
	if item.Error {
		title = tr(v.theme, "Error · completion not confirmed", "错误 · 未确认完成")
	} else if item.Running {
		title = tr(v.theme, "Partial result", "部分结果")
	}
	v.heading(title)
	v.resultBody(item)
}

func (v *toolVisual) resultBody(item view.Item) {
	if item.Text != "" {
		v.output(item.Text)
	} else if item.Running {
		v.line(tr(v.theme, "Waiting for output…", "等待输出…"), v.theme.Warning)
	} else if item.HasResult {
		v.line(tr(v.theme, "(empty result)", "（结果为空）"), visualDim(v.theme))
	} else {
		v.line(tr(v.theme, "No result recorded", "没有记录结果"), visualDim(v.theme))
	}
}

// section decodes a fresh map; dropping fields here never mutates saved payloads.
func (v *toolVisual) section(raw json.RawMessage, metadata bool) {
	title, invalid := "Parameters", "Parameters unavailable · incomplete or invalid payload"
	if metadata {
		title, invalid = "Metadata", "Result metadata unavailable · invalid payload"
	}
	value, ok := visualJSON(raw)
	if !ok {
		v.heading(invalid)
		return
	}
	if value == nil {
		return
	}
	if m, ok := value.(map[string]any); ok {
		if metadata {
			trunc, _ := m["truncation"].(map[string]any)
			delete(trunc, "content")
		} else {
			delete(m, "command")
			delete(m, "cmd")
			delete(m, "script")
		}
		if len(m) == 0 {
			return
		}
	}
	v.heading(title)
	v.structured(value, 0, "")
}

// toolDetailRows renders saved payloads only. No preview reads or executes files.
// The caller owns the invocation row, frame, folding and transcript offsets.
func toolDetailRows(item view.Item, theme config.Theme, width int, providers ...*ToolViews) []string {
	if width <= 0 {
		return nil
	}
	tools := at(providers, 0)
	if tools != nil && tools.Detail != nil {
		if rows, ok := tools.Detail(cardHost(), item, theme, width); ok {
			return rows
		}
	}
	name := visualName(item.ToolName)
	v := &toolVisual{theme: theme, width: width}
	switch name {
	case "read":
		return readDetailRows(item, theme, width)
	case "bash":
		return bashDetailRows(item, theme, width)
	case "codemode":
		return codemodeRows(item, theme, width)
	case "filechange":
		return fileChangeRows(item, theme, width)
	case "edit", "write":
		return changeDiffRows(item, theme, width)
	case "shell", "powershell":
		args := visualMap(item.Arguments)
		command := visualString(args, "command", "cmd", "script")
		if command != "" {
			v.heading("Command")
			language := Variant(name == "powershell", "powershell", "bash")
			v.source(command, "", language, 1)
		}
		v.section(item.Arguments, false)
		v.result(item)
	default:
		if !extensionPolicy(item.ToolName, tools).Specialized {
			return genericToolRows(item, theme, width)
		}
	}
	v.section(item.Details, true)
	if len(v.rows) == 0 {
		v.line("No displayable result", visualDim(theme))
	}
	return v.rows
}

// toolPreview is a plain, compact description. It never includes object JSON;
// its caller is responsible for clipping and per-role coloring.
func toolPreview(item view.Item) string {
	if item.ToolSummary {
		return item.ToolHint
	}
	if visualName(item.ToolName) == "filechange" {
		if files := tooldata.FileChanges(item.Arguments); len(files) > 0 {
			path := oneLine(files[0].Path)
			if len(files) > 1 {
				return fmt.Sprintf("%s · +%d", path, len(files)-1)
			}
			return path
		}
		return oneLine(item.Text)
	}
	args := visualMap(item.Arguments)
	details := visualMap(item.Details)
	target := visualString(args, "path", "file_path", "filePath", "filename", "command", "cmd", "query", "pattern", "url", "code")
	name := visualName(item.ToolName)
	var summary string
	if name == "edit" {
		if diff := visualString(details, "diff", "patch"); diff != "" {
			a, d := diffCounts(diff)
			summary = fmt.Sprintf("+%d / −%d", a, d)
		} else if edits := tooldata.EditArguments(args); len(edits) > 0 {
			summary = fmt.Sprintf("%d replacement(s)", len(edits))
		}
	}
	if name == "write" {
		if content, ok := args["content"].(string); ok {
			summary = fmt.Sprintf("%d lines · %d bytes", tooldata.SourceLineCount(content), len(content))
		}
	}
	if name == "read" {
		if offset := visualInt(args, "offset", 0); offset > 0 {
			summary = fmt.Sprintf("from line %d", offset)
		}
	}
	if item.Error {
		summary = "" // a failed write/edit must show its error, not the requested change
	}
	if summary == "" && item.Text != "" && (!item.Error || strings.TrimSpace(Clean(item.Text)) != "") {
		if obj, ok := visualJSON([]byte(item.Text)); ok {
			summary = resultSynopsis(obj)
		} else {
			text := strings.TrimSpace(Clean(item.Text))
			summary, _, _ = strings.Cut(text, "\n")
			if n := strings.Count(text, "\n"); n > 0 && !item.Error {
				summary += fmt.Sprintf(" · %d lines", n+1)
			}
		}
	}
	if summary == "" {
		switch {
		case item.Error:
			summary = "Failed · no error output"
		case item.Running:
			summary = "Waiting for output…"
		case item.HasResult:
			summary = "Empty result"
		}
	}
	if target == "" && summary == "" {
		if tasks, ok := args["tasks"].([]any); ok {
			summary = fmt.Sprintf("%d task(s)", len(tasks))
		} else {
			target = visualString(args, "question", "objective", "prompt")
		}
	}
	target, summary = oneLine(target), oneLine(summary)
	if target != "" && summary != "" {
		return target + " · " + summary
	}
	return target + summary
}

const genericOutputRows = 8

func genericTool(name string, tools ...*ToolViews) bool {
	switch visualName(name) {
	case "read", "bash", "shell", "powershell", "edit", "write", "filechange", "codemode":
		return false
	default:
		return !extensionPolicy(name, at(tools, 0)).Specialized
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
	output.resultBody(item)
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
