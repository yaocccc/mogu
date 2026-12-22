package render

import (
	"bytes"
	"encoding/json"
	"fmt"
	"iter"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

func decodeToolJSON(data []byte) (any, bool) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, true
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var v any
	// Reject a trailing value without decoding it into a second object.
	if d.Decode(&v) != nil || len(bytes.Trim(data[d.InputOffset():], " \t\r\n")) != 0 {
		return nil, false
	}
	return v, true
}

// decodeToolText avoids copying ordinary tool output into a JSON decoder.
func decodeToolText(text string) (any, bool) {
	if s := strings.TrimSpace(text); s != "" && !strings.ContainsRune(`{["-0123456789tfn`, rune(s[0])) {
		return nil, false
	}
	return decodeToolJSON([]byte(text))
}

// decodeNestedJSON recognizes only encoded objects and arrays, leaving literal
// strings and number spellings unchanged.
func decodeNestedJSON(text string) (any, bool) {
	if s := strings.TrimSpace(text); s == "" || (s[0] != '{' && s[0] != '[') {
		return nil, false
	}
	return decodeToolJSON([]byte(text))
}

func sortedKeys(m map[string]any) []string { return slices.Sorted(maps.Keys(m)) }

func decodeToolMap(raw json.RawMessage) map[string]any {
	v, _ := decodeToolJSON(raw)
	m, _ := v.(map[string]any)
	return m
}

func toolPath(m map[string]any) string {
	return toolStringField(m, "path", "file_path", "filePath", "filename")
}

func toolStringField(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if s, ok := m[key].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// ToolArgumentTarget extracts the first non-empty string argument among keys.
func ToolArgumentTarget(raw json.RawMessage, keys ...string) string {
	return toolStringField(decodeToolMap(raw), keys...)
}

func toolIntField(m map[string]any, key string, fallback int) int {
	switch n := m[key].(type) {
	case json.Number:
		i, e := strconv.Atoi(string(n))
		if e == nil && i > 0 && i < 1<<30 {
			return i
		}
	case float64:
		if n > 0 && n < 1<<30 {
			return int(n)
		}
	}
	return fallback
}

func formatScalar(value any, yes, no string) string {
	switch x := value.(type) {
	case nil:
		return "—"
	case string:
		return Clean(x)
	case bool:
		return Variant(x, yes, no)
	default:
		return fmt.Sprint(x)
	}
}

func toolShortName(name string) string {
	name = strings.ToLower(name)
	return name[strings.LastIndexByte(name, '.')+1:]
}

func isReadImageText(text string) bool {
	return strings.TrimSpace(text) == "[image]" || strings.HasPrefix(text, "Read image file")
}

// A missing native kind is never proof of an add or a deletion.
type toolFileChange struct {
	Path string
	Diff string
	Kind struct {
		Type     string
		MovePath string `json:"move_path"`
	}
}

func decodeFileChanges(raw json.RawMessage) []toolFileChange {
	var files []toolFileChange
	if json.Unmarshal(raw, &files) != nil {
		return nil
	}
	return files
}

func (c toolFileChange) Name(lang i18n.Language) string {
	path := strings.Join(strings.Fields(c.Path), " ")
	if path == "" {
		path = lang.Text("(unknown path)", "（路径未知）")
	}
	switch c.Kind.Type {
	case "add":
		return lang.Text("Add", "新增") + " · " + path
	case "delete":
		return lang.Text("Delete", "删除") + " · " + path
	case "update":
		if dest := strings.Join(strings.Fields(c.Kind.MovePath), " "); dest != "" {
			return lang.Text("Move", "移动") + " · " + path + " → " + dest
		}
		return lang.Text("Update", "修改") + " · " + path
	}
	return path
}

// Adds and deletes carry whole file contents. A leading plus,
// minus or number in those files belongs to the source. Only updates and
// kind-less entries are interpreted as patch text.
func (c toolFileChange) Patch() (diff string, added, removed int) {
	diff = strings.TrimSuffix(strings.ReplaceAll(c.Diff, "\r\n", "\n"), "\n")
	if c.Diff == "" {
		return "", 0, 0
	}
	switch c.Kind.Type {
	case "add":
		return "+" + strings.ReplaceAll(diff, "\n", "\n+"), sourceLineCount(c.Diff), 0
	case "delete":
		return "-" + strings.ReplaceAll(diff, "\n", "\n-"), 0, sourceLineCount(c.Diff)
	case "update":
		if c.Kind.MovePath != "" {
			diff = strings.TrimSuffix(diff, "\n\nMoved to: "+c.Kind.MovePath)
		}
	}
	added, removed = diffCounts(diff)
	return
}

func (c toolFileChange) Heading(lang i18n.Language) (heading, diff string) {
	diff, added, removed := c.Patch()
	heading = c.Name(lang)
	if added+removed != 0 {
		heading += fmt.Sprintf("  +%d −%d", added, removed)
	}
	return
}

func fileChangeStatus(item view.Item, details map[string]any, theme config.Theme) (status, color string) {
	lang := theme.Language
	switch {
	case item.Error:
		switch details["status"] {
		case "declined":
			return lang.Text("Declined · proposed changes", "已拒绝 · 拟议变更"), theme.Error
		case "interrupted":
			return lang.Text("Interrupted · completion not confirmed", "已中断 · 未确认完成"), theme.Error
		}
		return lang.Text("Failed · completion not confirmed", "执行失败 · 未确认完成"), theme.Error
	case item.Running:
		return lang.Text("In progress · preview", "进行中 · 预览"), theme.Muted
	case !item.HasResult:
		return lang.Text("Completion not confirmed", "未确认完成"), theme.Muted
	default:
		return lang.Text("Changes applied", "已应用变更"), theme.Success
	}
}

func diffCounts(diff string) (added, removed int) {
	for kind := range diffLines(diff) {
		switch kind {
		case '+':
			added++
		case '-':
			removed++
		}
	}
	return
}

var scriptEnvelope = regexp.MustCompile(`^Script (completed|failed)\nWall time ([0-9]+(?:\.[0-9]+)?) seconds\nOutput:\n`)

// scriptOutput removes only a complete native executor header. The inspector
// retains all output blank lines; the transcript may trim one separator.
func scriptOutput(raw string) (output, state, seconds string) {
	output = strings.ReplaceAll(raw, "\r\n", "\n")
	if match := scriptEnvelope.FindStringSubmatch(output); match != nil {
		return output[len(match[0]):], match[1], match[2]
	}
	return output, "", ""
}

func sourceLineCount(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(strings.TrimSuffix(s, "\n"), "\n") + 1
}

func editArguments(args map[string]any) []map[string]any {
	var out []map[string]any
	value := args["edits"]
	if s, ok := value.(string); ok {
		if decoded, valid := decodeToolJSON([]byte(s)); valid {
			value = decoded
		}
	}
	switch edits := value.(type) {
	case []any:
		for _, e := range edits {
			if m, ok := e.(map[string]any); ok {
				out = append(out, m)
			}
		}
	case map[string]any:
		out = append(out, edits)
	}
	if _, ok := args["oldText"].(string); ok {
		if _, ok := args["newText"].(string); ok {
			out = append(out, map[string]any{"oldText": args["oldText"], "newText": args["newText"]})
		}
	}
	return out
}

func readSource(text string, details map[string]any) (source, note string) {
	if trunc, ok := details["truncation"].(map[string]any); ok {
		if content, ok := trunc["content"].(string); ok {
			if after, ok0 := strings.CutPrefix(text, content); ok0 {
				return content, strings.TrimSpace(after)
			}
		}
		if first, _ := trunc["firstLineExceedsLimit"].(bool); first {
			return "", text
		}
	}
	// Only remove recognizable final continuation notices, not arbitrary
	// bracketed file content or every line resembling an informational message.
	if i := strings.LastIndex(text, "\n\n["); i >= 0 {
		tail := text[i+2:]
		if strings.HasSuffix(tail, "]") && !strings.Contains(tail, "\n") && strings.Contains(tail, "Use offset=") && (strings.HasPrefix(tail, "[Showing lines ") || strings.Contains(tail, " more lines in file.")) {
			return text[:i], tail
		}
	}
	return text, ""
}

// diffLines recognizes unified headers outside hunks. Identical prefixes
// inside a hunk are real additions and deletions. Each caller chooses its
// own cleaning policy before counting, highlighting or wrapping the lines.
func diffLines(text string) iter.Seq2[byte, string] {
	return func(yield func(byte, string) bool) {
		inHunk := false
		for line := range strings.SplitSeq(text, "\n") {
			kind := byte(' ')
			switch {
			case strings.HasPrefix(line, "diff "):
				inHunk, kind = false, '@'
			case strings.HasPrefix(line, "@@"):
				inHunk, kind = true, '@'
			case !inHunk && (strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "--- ")):
				kind = '@'
			case strings.HasPrefix(line, "+"), strings.HasPrefix(line, "-"):
				kind = line[0]
			case strings.TrimSpace(line) == "...":
				kind = '.'
			}
			if !yield(kind, line) {
				return
			}
		}
	}
}
