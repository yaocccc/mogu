// Package tooldata decodes generic saved tool metadata without rendering it.
package tooldata

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

func DecodeJSON(data []byte) (any, bool) {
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

// DecodeText avoids copying ordinary tool output into a JSON decoder.
func DecodeText(text string) (any, bool) {
	if s := strings.TrimSpace(text); s != "" && !strings.ContainsRune(`{["-0123456789tfn`, rune(s[0])) {
		return nil, false
	}
	return DecodeJSON([]byte(text))
}

// NestedJSON recognizes only encoded objects and arrays, leaving literal
// strings and number spellings unchanged.
func NestedJSON(text string) (any, bool) {
	if s := strings.TrimSpace(text); s == "" || (s[0] != '{' && s[0] != '[') {
		return nil, false
	}
	// A valid value beginning with either delimiter must be a container.
	return DecodeJSON([]byte(text))
}

func Keys(m map[string]any) []string { return slices.Sorted(maps.Keys(m)) }

func DecodeMap(raw json.RawMessage) map[string]any {
	v, _ := DecodeJSON(raw)
	m, _ := v.(map[string]any)
	return m
}
func Path(m map[string]any) string {
	return StringField(m, "path", "file_path", "filePath", "filename")
}

func StringField(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if s, ok := m[key].(string); ok && s != "" {
			return s
		}
	}
	return ""
}
func IntField(m map[string]any, key string, fallback int) int {
	v := m[key]
	switch n := v.(type) {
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

// Scalar preserves JSON numbers and uses the caller's terminal sanitizer
// and labels for strings and booleans.
func Scalar(value any, clean func(string) string, yes, no string) string {
	switch x := value.(type) {
	case nil:
		return "—"
	case string:
		return clean(x)
	case bool:
		if x {
			return yes
		}
		return no
	default:
		return fmt.Sprint(x)
	}
}

func ToolName(name string) string {
	name = strings.ToLower(name)
	return name[strings.LastIndexByte(name, '.')+1:]
}
