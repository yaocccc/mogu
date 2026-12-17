package render

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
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

const readPreviewRows = 8

func readDetailRows(item view.Item, theme config.Theme, width int) []string {
	args := visualMap(item.Arguments)
	path := tooldata.Path(args)
	header := oneLine(path)
	var params []string
	for _, key := range []string{"offset", "limit"} {
		if value, ok := args[key]; ok && value != nil {
			params = append(params, visualLabel(key)+": "+oneLine(visualScalar(value)))
		}
	}
	if len(params) > 0 {
		header = strings.TrimSpace(header + " (" + strings.Join(params, ", ") + ")")
	}
	var rows []string
	if header != "" {
		rows = append(rows, fit(paint(header, visualDim(theme)), width), "")
	}
	var content []string
	truncated := false
	source, note := tooldata.ReadSource(item.Text, visualMap(item.Details))
	switch {
	case item.Error:
		content = visualWrap(paint("Error: "+Clean(item.Text), theme.Error), width)
	case strings.TrimSpace(item.Text) == "[image]" || strings.HasPrefix(item.Text, "Read image file"):
		content = visualWrap(paint("Image attachment · "+oneLine(item.Text), theme.Muted), width)
	case item.Text == "":
		text := Variant(item.Running, tr(theme, "Waiting for output…", "等待输出…"), tr(theme, "(no output)", "（无输出）"))
		content = visualWrap(paint(text, theme.Muted), width)
	default:
		lines := strings.SplitN(strings.TrimSuffix(source, "\n"), "\n", readPreviewRows+1)
		if len(lines) > readPreviewRows {
			lines = lines[:readPreviewRows]
			truncated = true
		}
		for i, line := range lines {
			line = cleanCode(line)
			head := ansi.Truncate(line, width*readPreviewRows+1, "")
			if head != line {
				truncated = true
			}
			lines[i] = head
		}
		content = codeRows(strings.Join(lines, "\n"), path, "", visualInt(args, "offset", 1), width, theme)
	}
	if len(content) > readPreviewRows {
		content = content[:readPreviewRows]
		truncated = true
	}
	rows = append(rows, content...)
	if truncated {
		rows = append(rows, fit(paint(tr(theme, "… (truncated)", "…（已截断）"), theme.Muted), width))
	}
	if note != "" && !item.Error {
		rows = append(rows, fit(paint(oneLine(note), theme.Muted), width))
	}
	return rows
}

const bashOutputRows = 8

func bashDetailRows(item view.Item, theme config.Theme, width int) []string {
	width = max(1, width)
	v := toolVisual{theme: theme, width: width}
	args := visualMap(item.Arguments)
	gap := func() {
		if len(v.rows) > 0 && v.rows[len(v.rows)-1] != "" {
			v.rows = append(v.rows, "")
		}
	}
	var parameters []string
	for _, key := range tooldata.Keys(args) {
		if key != "command" && key != "cmd" && key != "script" {
			parameters = append(parameters, visualLabel(key)+": "+oneLine(visualScalar(args[key])))
		}
	}
	var commandRows []string
	if command := visualString(args, "command", "cmd", "script"); command != "" {
		commandRows = highlightedLines(command, "", "bash", theme)
	}
	if len(parameters) > 0 {
		if len(commandRows) == 0 {
			commandRows = []string{""}
		}
		last := len(commandRows) - 1
		separator := Variant(commandRows[last] != "", " ", "")
		commandRows[last] += separator + paint("("+strings.Join(parameters, ", ")+")", visualDim(theme))
	}
	for _, line := range commandRows {
		v.rows = append(v.rows, visualWrap(line, width)...)
	}
	if len(item.Arguments) > 0 {
		if _, ok := visualJSON(item.Arguments); !ok {
			gap()
			v.line("Parameters unavailable · incomplete or invalid payload", theme.Warning)
		}
	}
	gap()
	output := cleanCode(item.Text)
	if strings.TrimSpace(output) == "" {
		v.line(tr(theme, "(no output)", "（无输出）"), visualDim(theme))
	} else {
		color := Variant(item.Error, theme.Error, theme.Text)
		lines := strings.SplitN(strings.TrimSuffix(output, "\n"), "\n", bashOutputRows+1)
		used, truncated := 0, false
		for i, line := range lines {
			remaining := bashOutputRows - used
			// Bound wrapping of long single-line output as well as multiline output.
			head := ansi.Truncate(line, width*remaining+1, "")
			wrapped := visualWrap(head, width)
			take := min(remaining, len(wrapped))
			for _, row := range wrapped[:take] {
				v.rows = append(v.rows, paint(row, color))
			}
			used += take
			if take < len(wrapped) || len(head) < len(line) || (used == bashOutputRows && i < len(lines)-1) {
				truncated = true
				break
			}
		}
		if truncated {
			v.line(tr(theme, "… (truncated)", "…（已截断）"), theme.Muted)
		}
	}
	// Preserve useful saved exit/truncation metadata without a section heading.
	details := visualMap(item.Details)
	if len(details) > 0 {
		gap()
		for _, key := range tooldata.Keys(details) {
			v.structured(details[key], 0, key)
		}
	}
	return v.rows
}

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

// table uses a compact view only when every saved scalar fits. Nested, sparse,
// multiline or narrow results retain the lossless field-by-field presentation.
func (v *toolVisual) table(items []any, indent string) bool {
	if len(items) < 2 {
		return false
	}
	first, ok := items[0].(map[string]any)
	if !ok || len(first) < 2 || len(first) > 6 {
		return false
	}
	keys := tooldata.Keys(first)
	// Preserve attachment redaction and source-code-specific rendering.
	if slices.ContainsFunc(keys, func(k string) bool { return k == "data" || k == "code" || k == "command" || k == "content" }) {
		return false
	}
	widths := make([]int, len(keys))
	headers := make([]string, len(keys))
	for i, k := range keys {
		headers[i] = oneLine(visualLabel(k))
		widths[i] = ansi.StringWidth(headers[i])
	}
	rows := make([][]string, len(items))
	for i, item := range items {
		obj, ok := item.(map[string]any)
		if !ok || len(obj) != len(keys) {
			return false
		}
		rows[i] = make([]string, len(keys))
		for j, key := range keys {
			value, exists := obj[key]
			if !exists {
				return false
			}
			switch x := value.(type) {
			case map[string]any, []any:
				return false
			case string:
				if _, nested := tooldata.NestedJSON(x); nested || strings.ContainsAny(x, "\n\r\t") {
					return false
				}
			}
			rows[i][j] = oneLine(visualScalar(value))
			widths[j] = max(widths[j], ansi.StringWidth(rows[i][j]))
		}
	}
	total := ansi.StringWidth(indent) + (len(keys)-1)*3
	for _, w := range widths {
		total += w
	}
	if total > v.width {
		return false
	}
	renderRow := func(cells []string) string {
		parts := make([]string, len(cells))
		for i, cell := range cells {
			parts[i] = cell + strings.Repeat(" ", widths[i]-ansi.StringWidth(cell))
		}
		return indent + strings.Join(parts, " │ ")
	}
	v.line(renderRow(headers), v.theme.Accent)
	rules := make([]string, len(keys))
	for i, w := range widths {
		rules[i] = strings.Repeat("─", w)
	}
	v.line(indent+strings.Join(rules, "─┼─"), v.theme.Muted)
	for _, row := range rows {
		v.line(renderRow(row), v.theme.Text)
	}
	return true
}

func resultSynopsis(value any) string {
	switch x := value.(type) {
	case map[string]any:
		if mime := visualString(x, "mimeType", "mime_type"); strings.HasPrefix(mime, "image/") {
			if _, exists := x["data"]; exists {
				return "Image attachment · " + mime
			}
		}
		if s := visualString(x, "error", "message", "summary", "status"); s != "" {
			return s
		}
		keys := tooldata.Keys(x)
		parts := make([]string, 0, 3)
		for _, key := range keys {
			parts = append(parts, visualLabel(key)+": "+fieldSynopsis(x[key]))
			if len(parts) == 3 {
				break
			}
		}
		if len(parts) == 0 {
			return "empty object"
		}
		if len(keys) > len(parts) {
			parts = append(parts, fmt.Sprintf("+%d fields", len(keys)-len(parts)))
		}
		return strings.Join(parts, " · ")
	case []any:
		return fmt.Sprintf("%d result item(s)", len(x))
	default:
		return visualScalar(value)
	}
}

func fieldSynopsis(v any) string {
	switch child := v.(type) {
	case []any:
		return fmt.Sprintf("%d items", len(child))
	case map[string]any:
		return fmt.Sprintf("%d fields", len(child))
	default:
		return visualScalar(child)
	}
}

// Native dist/extensions/codemode/execute.js publishes details.calls snapshots.
// Each record contains id/name/args/status plus optional durationMs/error/cost;
// args is a preformatted string, not the original argument object.
type codemodeCall struct {
	Name, Args, Status, Error string
	DurationMS                *float64 `json:"durationMs"`
	Cost                      *float64
}

func codemodeArgs(raw string) string {
	if raw == "" {
		return ""
	}
	value, ok := visualJSON([]byte(raw))
	if !ok {
		if strings.HasPrefix(strings.TrimSpace(raw), "{") || strings.HasPrefix(strings.TrimSpace(raw), "[") {
			return "parameters (incomplete preview)"
		}
		return oneLine(raw)
	}
	switch args := value.(type) {
	case map[string]any:
		var parts []string
		for _, k := range tooldata.Keys(args) {
			parts = append(parts, oneLine(k)+": "+oneLine(fieldSynopsis(args[k])))
		}
		return strings.Join(parts, " · ")
	case []any:
		return fmt.Sprintf("%d argument items", len(args))
	default:
		return oneLine(visualScalar(value))
	}
}
func finiteNonnegative(v *float64) bool {
	return v != nil && *v >= 0 && !math.IsNaN(*v) && !math.IsInf(*v, 0)
}
func codemodeCost(cost float64) string {
	if cost >= .01 {
		return fmt.Sprintf("$%.2f", cost)
	}
	return fmt.Sprintf("$%.2g", cost)
}

func codemodeRows(item view.Item, theme config.Theme, width int) []string {
	if width <= 0 {
		return nil
	}
	args := visualMap(item.Arguments)
	var rows []string
	code, valid := args["code"].(string)
	if !valid {
		code, valid = args["script"].(string)
	}
	if valid {
		// Unlike file previews, script rows deliberately have no line-number gutter.
		highlighted := highlightedLines(code, "", "javascript", theme)
		expected := strings.Count(cleanCode(code), "\n") + 1
		if len(highlighted) > expected {
			highlighted = highlighted[:expected]
		}
		for _, line := range highlighted {
			rows = append(rows, visualWrap(line, width)...)
		}
	} else {
		rows = append(rows, visualWrap(paint("Script unavailable · incomplete arguments", theme.Muted), width)...)
	}
	appendSection := func(section []string) {
		if len(section) == 0 {
			return
		}
		if len(rows) > 0 && rows[len(rows)-1] != "" {
			rows = append(rows, "")
		}
		rows = append(rows, section...)
	}
	var details struct {
		Calls          []json.RawMessage
		FullOutputPath string
	}
	if len(item.Details) > 0 && string(item.Details) != "null" {
		if json.Unmarshal(item.Details, &details) != nil {
			appendSection(visualWrap(paint("Call trace unavailable · invalid metadata", theme.Muted), width))
		}
	}
	var calls []string
	priced, total := 0, 0.0
	for _, raw := range details.Calls {
		var call codemodeCall
		if json.Unmarshal(raw, &call) != nil || call.Name == "" {
			calls = append(calls, visualWrap(paint("? Call trace entry unavailable", theme.Muted), width)...)
			continue
		}
		symbol, color := "○", theme.Muted
		switch call.Status {
		case "ok":
			symbol, color = "✓", theme.Success
		case "running":
			symbol, color = "○", visualDim(theme)
		case "error":
			symbol, color = "✗", theme.Error
		case "cancelled":
			symbol = "⊘"
		}
		name := oneLine(call.Name)
		line := paint(symbol, color) + " " + paint(name, theme.Accent)
		if preview := codemodeArgs(call.Args); preview != "" {
			line += "  " + paint(preview, visualDim(theme))
		}
		suffix := ""
		if finiteNonnegative(call.DurationMS) {
			if *call.DurationMS < 1000 {
				suffix = fmt.Sprintf("%.0fms", *call.DurationMS)
			} else {
				suffix = fmt.Sprintf("%.1fs", *call.DurationMS/1000)
			}
		}
		if finiteNonnegative(call.Cost) && *call.Cost > 0 {
			if suffix != "" {
				suffix += " "
			}
			suffix += codemodeCost(*call.Cost)
			total += *call.Cost
			priced++
		}
		if suffix != "" {
			suffix = paint(" "+suffix, visualDim(theme))
			if width > ansi.StringWidth(suffix)+3 {
				line = fit(line, width-ansi.StringWidth(suffix)) + suffix
			} else {
				line = fit(line+suffix, width)
			}
		} else {
			line = fit(line, width)
		}
		calls = append(calls, line)
		if call.Error != "" {
			for _, line := range visualWrap(paint(Clean(call.Error), theme.Error), max(1, width-2)) {
				if width > 2 {
					line = "  " + line
				}
				calls = append(calls, line)
			}
		}
	}
	if priced > 1 {
		calls = append(calls, visualWrap(paint("Model calls: "+codemodeCost(total), theme.Muted), width)...)
	}
	appendSection(calls)
	// The native renderer also retains the script's explicit output after its
	// trace. Only its generated header is removed, never substantive output.
	output, state, _ := tooldata.ScriptOutput(item.Text)
	if state != "" {
		output = strings.TrimPrefix(output, "\n")
	}
	if strings.TrimSpace(output) != "" {
		v := toolVisual{theme: theme, width: width}
		v.output(output)
		appendSection(v.rows)
	}
	if item.Error || state == "failed" {
		appendSection(visualWrap(paint(tr(theme, "Script failed", "脚本失败"), theme.Error), width))
	} else if item.Running && len(details.Calls) == 0 {
		appendSection(visualWrap(paint(tr(theme, "○ Running", "○ 运行中"), visualDim(theme)), width))
	}
	if details.FullOutputPath != "" {
		appendSection(visualWrap(paint("Full output: "+oneLine(details.FullOutputPath), theme.Muted), width))
	}
	return rows
}

// A dedicated, trusted styled title avoids relaxing frame's untrusted-title
// sanitization for other tools. Only renderer-generated name/token SGR enters it.
func codemodeFrame(body []string, item view.Item, theme config.Theme, width int) []string {
	if minimalStyle(theme) || toolGutter(theme) {
		return frame(body, "", width, "tool", false, width, theme)
	}
	border := Variant(item.Error, theme.Error, theme.Border)
	rows := frame(body, "", width, border, false, width)
	title := paint("codemode", theme.Muted)
	if badge := tokenBadge(item.EstimatedTokens, theme); badge != "" {
		title += " " + badge
	}
	title = fit(title, max(0, width-6))
	rows[0] = paint("┌─ ", border) + title + paint(" "+strings.Repeat("─", max(0, width-5-ansi.StringWidth(title)))+"┐", border)
	rows[len(rows)-1] = paint("└"+strings.Repeat("─", max(0, width-2))+"┘", border)
	kind := Variant(item.Error, "error", "codemode")
	rows = frames.Gradient(kind, rows, width, theme)
	// Keep the semantic token badge colors inside the gradient border.
	rows[0] = ansi.Cut(rows[0], 0, 3) + title + ansi.Cut(rows[0], 3+ansi.StringWidth(title), width)
	return rows
}
