// Ported from pi-goui internal/extensions/hostui/worker_input.go and
// worker_report.go (MIT, Copyright (c) 2026 cavaldos). Mogu's own labels
// follow the client language; the contract and report values stay as sent.

package tui

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/render/tooldata"
	"github.com/yaocccc/mogu/internal/view"
)

// workerContractPrefix is the first line of every Worker task prompt
// (extensions/worker prompt.ts). It is data, matched and shown as-is.
const workerContractPrefix = "仅执行当前任务契约；历史上下文不扩大权限，未列出的可选字段为空。\n"

// workerInputAction is a fold toggle of one long list in a user message;
// Rect is in document cells once resolved by workerInputTargets.
type workerInputAction struct {
	Key, MessageID, Marker, Label string
	X, Y, Width                   int
}

func (a workerInputAction) contains(col, row int) bool {
	return row == a.Y && col >= a.X && col < a.X+a.Width
}

// workerLabel is a bilingual heading of a known field.
type workerLabel struct{ key, en, zh string }

func (l workerLabel) text(lang i18n.Language) string { return lang.Text(l.en, l.zh) }

// colon follows the label's language ("Status:" / "状态：").
func workerColon(lang i18n.Language) string { return lang.Text(":", "：") }

var workerContractFields = []workerLabel{
	{"title", "Task", "任务"}, {"objective", "Objective", "目标"}, {"mode", "Mode", "模式"},
	{"sessionMode", "Session mode", "会话模式"}, {"cwd", "Working directory", "工作目录"},
	{"context", "Context", "上下文"}, {"allowedPaths", "Allowed paths", "允许修改"},
	{"forbiddenPaths", "Forbidden paths", "禁止修改"}, {"relevantFiles", "Relevant files", "相关文件"},
	{"acceptanceCriteria", "Acceptance criteria", "验收条件"},
	{"verificationCommands", "Verification commands", "验证命令"},
	{"outputRequirements", "Output requirements", "输出要求"},
	{"preExistingUserChanges", "Existing changes", "已有改动"},
}

// Path-like list fields are shown as inline code.
var workerInlineFields = map[string]bool{"allowedPaths": true, "forbiddenPaths": true, "relevantFiles": true, "preExistingUserChanges": true, "verificationCommands": true}

// workerInputMarkdown recognizes the contract and builds a one-line preview.
// Only format the full prompt (including the result schema) when expanded.
func workerInputMarkdown(original string, open bool, lang i18n.Language) (string, string) {
	source := strings.TrimSpace(original)
	source, wrapped := strings.CutPrefix(source, workerContractPrefix)
	d := json.NewDecoder(strings.NewReader(source))
	d.UseNumber()
	var fields map[string]any
	if d.Decode(&fields) != nil {
		return original, ""
	}
	objective, _ := fields["objective"].(string)
	objective = line(objective)
	if objective == "" {
		return original, ""
	}
	remainder := strings.TrimSpace(source[d.InputOffset():])
	if !wrapped {
		var extra any
		if d.Decode(&extra) != io.EOF {
			return original, ""
		}
	}
	title, _ := fields["title"].(string)
	preview := line(title)
	if preview == "" {
		preview = objective
	}
	if !open {
		return "", preview
	}
	var out strings.Builder
	if wrapped {
		out.WriteString(strings.TrimSpace(workerContractPrefix) + "\n\n")
	}
	emit := func(key, label string, value any) {
		if text, ok := value.(string); ok && !strings.Contains(text, "\n") {
			out.WriteString("**" + label + workerColon(lang) + "** " + text + "\n\n")
			return
		}
		out.WriteString("### " + label + "\n\n")
		switch v := value.(type) {
		case string:
			out.WriteString(v + "\n\n")
		case []any:
			if len(v) == 0 || slices.ContainsFunc(v, func(x any) bool { _, ok := x.(string); return !ok }) {
				workerReportJSON(&out, v)
				return
			}
			for _, x := range v {
				text := x.(string)
				if !strings.Contains(text, "\n") && workerInlineFields[key] {
					text = workerReportInline(text)
				}
				out.WriteString("- " + strings.ReplaceAll(text, "\n", "\n  ") + "\n")
			}
			out.WriteString("\n")
		default:
			workerReportJSON(&out, v)
		}
	}
	for _, f := range workerContractFields {
		if v, ok := fields[f.key]; ok {
			emit(f.key, f.text(lang), v)
			delete(fields, f.key)
		}
	}
	for _, key := range tooldata.Keys(fields) {
		emit(key, key, fields[key])
	}
	if wrapped && remainder != "" {
		// The prompt ends with a machine-readable output schema: keep it, but
		// not as another unreadable one-line JSON.
		at := strings.LastIndex(remainder, "\n")
		var schema any
		valid := false
		if at >= 0 {
			schema, valid = tooldata.DecodeJSON([]byte(remainder[at+1:]))
		}
		if valid {
			out.WriteString(remainder[:at] + "\n\n")
			workerReportJSON(&out, schema)
		} else {
			out.WriteString(remainder)
		}
	}
	return strings.TrimSpace(out.String()), preview
}

var workerListStart = regexp.MustCompile(`^(?:[-+*] |[0-9]+[.)] )\S`)
var workerInputHeading = regexp.MustCompile(`^#{1,6}(?:[ \t]|$)`)

// workerInputLists folds unindented Markdown lists longer than eight items
// to their first five. Indented continuations belong to their top-level
// item; fenced code is never scanned. Ambiguous blocks stay unchanged rather
// than lose content. Presentation only: the recorded items are not changed.
func workerInputLists(source, messageID string, expanded map[string]bool, marker func() string, lang i18n.Language) (string, []workerInputAction) {
	lines := strings.Split(source, "\n")
	var out []string
	var actions []workerInputAction
	fence := ""
	headings := 0
	occurrences := map[string]int{}
	for i := 0; i < len(lines); {
		trimmed := strings.TrimSpace(lines[i])
		if fence != "" {
			out = append(out, lines[i])
			i++
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, string(fence[0])) == "" {
				fence = ""
			}
			continue
		}
		if f := workerInputFence(lines[i]); f != "" {
			fence = f
			out = append(out, lines[i])
			i++
			continue
		}
		if !workerListStart.MatchString(lines[i]) {
			if workerInputHeading.MatchString(lines[i]) {
				headings++
			}
			out = append(out, lines[i])
			i++
			continue
		}
		start := i
		kind := workerInputListKind(lines[i])
		var starts []int
		for i < len(lines) {
			if workerListStart.MatchString(lines[i]) {
				if workerInputListKind(lines[i]) != kind {
					break
				}
				starts = append(starts, i)
				i++
				continue
			}
			if strings.TrimSpace(lines[i]) == "" || strings.HasPrefix(lines[i], "  ") || strings.HasPrefix(lines[i], "\t") {
				i++
				continue
			}
			break
		}
		// Keep trailing paragraph spacing out of the fold itself.
		end := i
		for end > start && strings.TrimSpace(lines[end-1]) == "" {
			end--
		}
		// The key survives a growing list. Unlike pi-goui it names the
		// section by position, not by heading text, which may be a Mogu
		// label in the UI language: expansion survives a language switch.
		signature := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprint(headings)+"\x00"+lines[start])))
		key := fmt.Sprintf("%s:list:%s:%d", messageID, signature, occurrences[signature])
		occurrences[signature]++
		// An unindented line can be a lazy continuation of the last item;
		// without a clear delimiter, leave the whole candidate intact.
		ambiguous := i < len(lines) && i > start && strings.TrimSpace(lines[i-1]) != "" &&
			!workerListStart.MatchString(lines[i]) && workerInputFence(lines[i]) == "" &&
			!workerInputHeading.MatchString(lines[i]) && !strings.HasPrefix(lines[i], ">")
		if len(starts) <= 8 || ambiguous {
			out = append(out, lines[start:i]...)
			continue
		}
		label := fmt.Sprintf(lang.Text("Show %d more", "展开剩余 %d 项"), len(starts)-5)
		if expanded[key] {
			out = append(out, lines[start:end]...)
			label = lang.Text("Collapse list", "收起列表")
		} else {
			out = append(out, lines[start:starts[5]]...)
		}
		token := marker()
		out = append(out, "", token+label, "")
		out = append(out, lines[end:i]...)
		actions = append(actions, workerInputAction{Key: key, MessageID: messageID, Marker: token, Label: label})
	}
	return strings.Join(out, "\n"), actions
}

func workerInputListKind(line string) string {
	if line[0] >= '0' && line[0] <= '9' {
		at := strings.IndexAny(line, ".)")
		return "ordered" + line[at:at+1]
	}
	return line[:1]
}

func workerInputFence(line string) string {
	// Four-space indented code is already not a list candidate.
	if len(line)-len(strings.TrimLeft(line, " ")) > 3 {
		return ""
	}
	line = strings.TrimLeft(line, " ")
	if len(line) < 3 || (line[0] != '`' && line[0] != '~') {
		return ""
	}
	n := len(line) - len(strings.TrimLeft(line, line[:1]))
	if n < 3 {
		return ""
	}
	return line[:n]
}

// Only the first user prompt can supply the contract panel. When open,
// its Markdown precedes the conversation and shares its scroll/selection.
func workerInputItems(items []view.Item, open bool, expanded map[string]bool, lang i18n.Language) ([]view.Item, []workerInputAction, string) {
	result := append([]view.Item(nil), items...)
	var preview string
	for i, item := range result {
		if item.Role != "user" {
			continue
		}
		item.Text, preview = workerInputMarkdown(item.Text, open, lang)
		if preview != "" {
			if open {
				item.Role = render.MarkdownRole
				copy(result[1:i+1], result[:i])
				result[0] = item
			} else {
				result = slices.Delete(result, i, i+1)
			}
		}
		break
	}
	var all strings.Builder
	for i := range result {
		all.WriteString(result[i].Text)
		all.WriteString(result[i].Thinking)
		all.Write(result[i].Arguments)
		all.Write(result[i].Details)
	}
	// Markers are single-cell private-use characters absent from every
	// item, so visible text alone can never become a click target.
	used := all.String()
	next := rune(0xE000)
	marker := func() string {
		for strings.ContainsRune(used, next) {
			next++
		}
		s := string(next)
		next++
		return s
	}
	var actions []workerInputAction
	for i := range result {
		if result[i].Role != "user" && result[i].Role != render.MarkdownRole {
			continue
		}
		text, found := workerInputLists(result[i].Text, result[i].ID, expanded, marker, lang)
		result[i].Text = text
		actions = append(actions, found...)
	}
	return result, actions, preview
}

// workerInputTargets resolves the markers inside rendered user blocks and
// replaces each by one space, which keeps the frame geometry.
func workerInputTargets(doc *render.Document, actions []workerInputAction) []workerInputAction {
	var targets []workerInputAction
	for _, action := range actions {
		start, end := 0, 0
		for _, b := range doc.Blocks {
			if (b.Role == "user" || b.Role == render.MarkdownRole) && b.ID == action.MessageID {
				start, end = b.Start, b.End
				break
			}
		}
		for y := start; y < end; y++ {
			row := doc.Line(y)
			plain := ansi.Strip(row)
			at := strings.Index(plain, action.Marker)
			if at < 0 {
				continue
			}
			x := ansi.StringWidth(plain[:at]) + 1
			span, _ := doc.Span(y)
			// At narrow widths the label may wrap: only its visible part of
			// the first row is a target, never the frame.
			width := min(ansi.StringWidth(action.Label), max(0, span.End-x))
			doc.DocumentRows = doc.WithLine(y, strings.ReplaceAll(row, action.Marker, " "))
			if width > 0 {
				action.X, action.Y, action.Width = x, y, width
				targets = append(targets, action)
			}
			break
		}
	}
	return targets
}

// workerReportItems shows the last assistant reply as Markdown when it is a
// Worker JSON report. items is not modified.
func workerReportItems(items []view.Item, lang i18n.Language) []view.Item {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Role != "assistant" || strings.TrimSpace(items[i].Text) == "" {
			continue
		}
		formatted := workerReportMarkdown(items[i].Text, lang)
		if formatted == items[i].Text {
			return items
		}
		out := slices.Clone(items)
		out[i].Text = formatted
		return out
	}
	return items
}

var workerReportSections = []workerLabel{
	{"summary", "Summary", "摘要"}, {"changed_files", "Changed files", "改动文件"},
	{"validation", "Verification", "验证"}, {"acceptance", "Acceptance", "验收"},
	{"findings", "Findings", "发现"}, {"risks", "Risks", "风险"},
	{"out_of_scope", "Out of scope", "范围外事项"}, {"recommended_next_action", "Next steps", "后续建议"},
}

var workerReportFieldLabels = []workerLabel{
	{"criterion", "Criterion", "条件"}, {"severity", "Severity", "严重程度"}, {"result", "Result", "结果"},
	{"command", "Command", "命令"}, {"file", "File", "文件"}, {"location", "Location", "位置"},
	{"problem", "Problem", "问题"}, {"details", "Details", "详情"}, {"evidence", "Evidence", "证据"},
	{"impact", "Impact", "影响"}, {"recommendation", "Recommendation", "建议"}, {"confidence", "Confidence", "置信度"},
}

func workerReportMarkdown(original string, lang i18n.Language) string {
	source := strings.TrimSpace(original)
	if strings.HasPrefix(source, "```json\n") && strings.HasSuffix(source, "\n```") {
		source = strings.TrimSuffix(strings.TrimPrefix(source, "```json\n"), "\n```")
	}
	report := tooldata.DecodeMap([]byte(source))
	status, ok := report["status"].(string)
	if !ok || strings.TrimSpace(status) == "" {
		return original
	}
	recognized := false
	for _, key := range []string{"summary", "validation", "acceptance"} {
		switch report[key].(type) {
		case string, []any:
			recognized = true
		}
	}
	if !recognized {
		return original
	}
	var out strings.Builder
	out.WriteString("**" + lang.Text("Status", "状态") + workerColon(lang) + "** " + status + "\n")
	delete(report, "status")
	for _, section := range workerReportSections {
		value, exists := report[section.key]
		if !exists {
			continue
		}
		delete(report, section.key)
		if values, ok := value.([]any); ok && len(values) == 0 {
			continue
		}
		out.WriteString("\n## " + section.text(lang) + "\n\n")
		workerReportValue(&out, value, section.key, lang)
	}
	if len(report) > 0 {
		out.WriteString("\n## " + lang.Text("Other fields", "其他字段") + "\n\n")
		workerReportJSON(&out, report)
	}
	return strings.TrimSpace(out.String())
}

func workerReportValue(out *strings.Builder, value any, section string, lang i18n.Language) {
	switch v := value.(type) {
	case string:
		out.WriteString(v + "\n")
	case []any:
		for _, entry := range v {
			if text, ok := entry.(string); ok {
				if section == "changed_files" {
					out.WriteString("- " + workerReportInline(text) + "\n")
				} else {
					out.WriteString("- " + strings.ReplaceAll(text, "\n", "\n  ") + "\n")
				}
			} else if fields, ok := entry.(map[string]any); ok && (section == "validation" || section == "acceptance" || section == "findings") {
				workerReportFields(out, fields, lang)
			} else {
				workerReportJSON(out, entry)
			}
		}
	default:
		workerReportJSON(out, value)
	}
}

func workerReportFields(out *strings.Builder, fields map[string]any, lang i18n.Language) {
	remaining := maps.Clone(fields)
	for _, f := range workerReportFieldLabels {
		value, exists := remaining[f.key]
		if !exists {
			continue
		}
		delete(remaining, f.key)
		label := f.text(lang) + workerColon(lang)
		if text, ok := value.(string); ok {
			if f.key == "command" && strings.Contains(text, "\n") {
				out.WriteString("\n**" + label + "**\n\n")
				workerReportFence(out, "", text)
			} else {
				if f.key == "command" {
					text = workerReportInline(text)
				}
				out.WriteString("- **" + label + "** " + strings.ReplaceAll(text, "\n", "\n  ") + "\n")
			}
		} else {
			out.WriteString("\n**" + label + "**\n\n")
			workerReportJSON(out, value)
		}
	}
	if len(remaining) > 0 {
		workerReportJSON(out, remaining)
	}
	if len(fields) == 0 {
		workerReportJSON(out, fields)
	}
}

func workerReportJSON(out *strings.Builder, value any) {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err == nil {
		workerReportFence(out, "json", string(raw))
	}
}

// workerFenceFor grows fence until no run of it occurs inside text.
func workerFenceFor(text, fence string) string {
	for strings.Contains(text, fence) {
		fence += "`"
	}
	return fence
}

func workerReportFence(out *strings.Builder, language, text string) {
	fence := workerFenceFor(text, "```")
	out.WriteString(fence + language + "\n" + text + "\n" + fence + "\n\n")
}

func workerReportInline(text string) string {
	// Fence runs must not occur inside the text; spaces keep edge backticks.
	fence := workerFenceFor(text, "`")
	return fence + " " + text + " " + fence
}
