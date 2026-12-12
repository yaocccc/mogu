package tooldata

import (
	"iter"
	"regexp"
	"strings"
)

var scriptEnvelope = regexp.MustCompile(`^Script (completed|failed)\nWall time ([0-9]+(?:\.[0-9]+)?) seconds\nOutput:\n`)

// ScriptOutput removes only a complete native executor header. The inspector
// retains all output blank lines; the transcript may trim one separator.
func ScriptOutput(raw string) (output, state, seconds string) {
	output = strings.ReplaceAll(raw, "\r\n", "\n")
	if match := scriptEnvelope.FindStringSubmatch(output); match != nil {
		return output[len(match[0]):], match[1], match[2]
	}
	return output, "", ""
}

func SourceLineCount(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(strings.TrimSuffix(s, "\n"), "\n") + 1
}
func EditArguments(args map[string]any) []map[string]any {
	var out []map[string]any
	value := args["edits"]
	if s, ok := value.(string); ok {
		if decoded, valid := DecodeJSON([]byte(s)); valid {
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
func ReadSource(text string, details map[string]any) (source, note string) {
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
	// Only remove pi's recognizable final continuation notices, not arbitrary
	// bracketed file content or every line resembling an informational message.
	if i := strings.LastIndex(text, "\n\n["); i >= 0 {
		tail := text[i+2:]
		if strings.HasSuffix(tail, "]") && !strings.Contains(tail, "\n") && strings.Contains(tail, "Use offset=") && (strings.HasPrefix(tail, "[Showing lines ") || strings.Contains(tail, " more lines in file.")) {
			return text[:i], tail
		}
	}
	return text, ""
}

// DiffLines recognizes unified headers outside hunks. Identical prefixes
// inside a hunk are real additions and deletions. Each caller chooses its
// own cleaning policy before counting, highlighting or wrapping the lines.
func DiffLines(text string) iter.Seq2[byte, string] {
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
