package store

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var ansiPattern = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)

// PromptText is the same bounded user projection for live and stored input.
func PromptText(s string) string { return Sanitize(s, maxToolTextBytes) }

// hasNonEmptySanitized reports whether Sanitize(string(b), maxBytes)
// (optionally whitespace-trimmed) is non-empty without allocating a string copy
// for typical valid UTF-8 payloads. Matches msg.text's utf8.Valid gate and is
// semantically identical to Sanitize(string(b), maxBytes).
func hasNonEmptySanitized(b []byte, maxBytes int, trimSpace bool) bool {
	if len(b) == 0 || !utf8.Valid(b) {
		return false
	}
	limit := len(b)
	if maxBytes > 0 && limit > maxBytes {
		limit = maxBytes
	}
	clean := true
	for i := 0; i < limit; {
		c := b[i]
		if c < utf8.RuneSelf {
			if (c >= 0x20 && c != 0x7f) || c == '\n' || c == '\t' {
				if !trimSpace || (c != ' ' && c != '\n' && c != '\t') {
					return true
				}
				i++
				continue
			}
			clean = false
			break
		}
		r, size := utf8.DecodeRune(b[i:])
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			clean = false
			break
		}
		if maxBytes > 0 && i+size > maxBytes {
			break
		}
		if !trimSpace || !unicode.IsSpace(r) {
			return true
		}
		i += size
	}
	if clean {
		return false
	}
	s := Sanitize(string(b), maxBytes)
	if trimSpace {
		return strings.TrimSpace(s) != ""
	}
	return s != ""
}

// Sanitize strips ANSI escape sequences and control characters (preserving
// newline and tab) and truncates safely on UTF-8 rune boundaries.
func Sanitize(s string, maxBytes int) string {
	limit := len(s)
	if maxBytes > 0 && limit > maxBytes {
		limit = maxBytes
	}
	clean := true
	i := 0
	for i < limit {
		c := s[i]
		if c < utf8.RuneSelf {
			if (c >= 0x20 && c != 0x7f) || c == '\n' || c == '\t' {
				i++
				continue
			}
			clean = false
			break
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size == 1) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			clean = false
			break
		}
		if maxBytes > 0 && i+size > maxBytes {
			break
		}
		i += size
	}
	if clean {
		return s[:i]
	}

	if strings.IndexByte(s, '\x1b') >= 0 {
		s = ansiPattern.ReplaceAllString(s, "")
	}
	var b strings.Builder
	if maxBytes > 0 {
		b.Grow(min(len(s), maxBytes))
	} else {
		b.Grow(len(s))
	}
	for _, r := range s {
		if r == '\n' || r == '\t' || (!unicode.IsControl(r) && !unicode.Is(unicode.Cf, r)) {
			if maxBytes > 0 && b.Len()+utf8.RuneLen(r) > maxBytes {
				break
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}

// isCleanASCIIJSON reports whether raw is strictly printable ASCII JSON (with
// no \u/\b/\f/\r escapes, nesting depth <= 32, and all object keys <= 256
// bytes), allowing SanitizeJSON to avoid a full Unmarshal/Marshal round-trip.
func isCleanASCIIJSON(raw []byte) bool {
	inStr := false
	escaped := false
	depth := 0
	strStart := 0
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c >= utf8.RuneSelf || c == 0x7f {
			return false
		}
		if inStr {
			if escaped {
				if c == 'u' || c == 'b' || c == 'f' || c == 'r' {
					return false
				}
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c < 0x20 {
				return false
			}
			if c == '"' {
				inStr = false
				if i-strStart > 256 {
					for j := i + 1; j < len(raw); j++ {
						if raw[j] == ' ' || raw[j] == '\t' || raw[j] == '\n' || raw[j] == '\r' {
							continue
						}
						if raw[j] == ':' {
							return false
						}
						break
					}
				}
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
			strStart = i + 1
		case '{', '[':
			depth++
			if depth > 32 {
				return false
			}
		case '}', ']':
			depth--
			if depth < 0 {
				return false
			}
		default:
			if c < 0x20 && c != ' ' && c != '\t' && c != '\n' && c != '\r' {
				return false
			}
		}
	}
	return !inStr && depth == 0
}

// SanitizeJSON parses valid JSON, recursively strips ANSI/control/Cf sequences
// from every decoded string key and value (catching JSON-escaped \u001b / \u202e),
// and re-marshals bounded to maxBytes.
func SanitizeJSON(raw []byte, maxBytes int) json.RawMessage {
	if len(raw) == 0 || (maxBytes > 0 && len(raw) > maxBytes) || !json.Valid(raw) {
		return nil
	}
	if isCleanASCIIJSON(raw) {
		return json.RawMessage(bytes.Clone(raw))
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return nil
	}
	out, err := json.Marshal(sanitizeJSONValue(v, maxBytes, 0))
	if err != nil || (maxBytes > 0 && len(out) > maxBytes) {
		return nil
	}
	return json.RawMessage(out)
}

func sanitizeJSONValue(v any, maxBytes, depth int) any {
	if depth > 32 {
		return nil
	}
	switch x := v.(type) {
	case string:
		return Sanitize(x, maxBytes)
	case []any:
		for i, elem := range x {
			x[i] = sanitizeJSONValue(elem, maxBytes, depth+1)
		}
		return x
	case map[string]any:
		var renamed map[string]any
		for k, val := range x {
			cleanK := Sanitize(k, 256)
			cleanV := sanitizeJSONValue(val, maxBytes, depth+1)
			if cleanK != k {
				if renamed == nil {
					renamed = make(map[string]any, len(x))
				}
				delete(x, k)
				renamed[cleanK] = cleanV
			} else {
				x[k] = cleanV
			}
		}
		for k, val := range renamed {
			x[k] = val
		}
		return x
	default:
		return v
	}
}
