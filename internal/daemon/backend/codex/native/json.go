package native

import (
	"context"
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// DecodeUnique rejects ambiguous native evidence before decoding identity,
// receipt or permission fields (including case-only duplicate keys).
func DecodeUnique(ctx context.Context, raw json.RawMessage, dst any) error {
	if err := uniqueObjects(ctx, raw); err != nil {
		return err
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return driver.ErrHistory
	}
	return nil
}

// encoding/json can merge repeated object fields when decoding a struct,
// whereas decoding into a map for the prefix hash keeps only the last value.
// Never authenticate an ambiguous response. Reject case-only duplicates too:
// encoding/json matches struct fields case-insensitively.
func uniqueObjects(ctx context.Context, raw []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return driver.ErrHistory
	}
	// json.Valid handles grammar and escapes. Only keys (quoted strings
	// followed by a colon) need decoding. Skip large values in place.
	var stack []map[string]bool
	tokens := 0
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case ' ', '\t', '\r', '\n', ':', ',':
			continue
		case '}', ']':
			stack = stack[:len(stack)-1]
			continue
		}
		if len(stack) > 256 {
			return driver.ErrHistory
		}
		tokens++
		if tokens&255 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		switch raw[i] {
		case '{', '[':
			stack = append(stack, nil)
		case '"':
			start := i
			escaped := false
			for i++; raw[i] != '"'; i++ {
				if raw[i] == '\\' {
					i++
					escaped = true
				}
			}
			k := i + 1
			for k < len(raw) {
				if b := raw[k]; b == ' ' || b == '\t' || b == '\r' || b == '\n' {
					k++
					continue
				}
				break
			}
			if k >= len(raw) || raw[k] != ':' {
				continue
			}
			var name string
			if escaped {
				if json.Unmarshal(raw[start:i+1], &name) != nil {
					return driver.ErrHistory
				}
				name = foldKeyName(name)
			} else {
				name = foldKeyBytes(raw[start+1 : i])
			}
			j := len(stack) - 1
			if stack[j] == nil {
				stack[j] = make(map[string]bool)
			}
			if stack[j][name] {
				return driver.ErrHistory
			}
			stack[j][name] = true
		}
	}
	return ctx.Err()
}

func foldKeyBytes(b []byte) string {
	upper := false
	for _, c := range b {
		if c >= utf8.RuneSelf {
			return strings.Map(foldKey, string(b))
		}
		if c >= 'A' && c <= 'Z' {
			upper = true
		}
	}
	if !upper {
		return string(b)
	}
	var buf [64]byte
	var dst []byte
	if len(b) <= len(buf) {
		dst = buf[:len(b)]
	} else {
		dst = make([]byte, len(b))
	}
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		dst[i] = c
	}
	return string(dst)
}

func foldKeyName(s string) string {
	upper := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= utf8.RuneSelf {
			return strings.Map(foldKey, s)
		}
		if c >= 'A' && c <= 'Z' {
			upper = true
		}
	}
	if !upper {
		return s
	}
	var buf [64]byte
	var dst []byte
	if len(s) <= len(buf) {
		dst = buf[:len(s)]
	} else {
		dst = make([]byte, len(s))
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		dst[i] = c
	}
	return string(dst)
}

// Match encoding/json's case folding even for aliases such as ſ and s.
func foldKey(r rune) rune {
	if r < utf8.RuneSelf {
		return unicode.ToLower(r)
	}
	for {
		next := unicode.SimpleFold(r)
		if next <= r {
			return unicode.ToLower(next)
		}
		r = next
	}
}
