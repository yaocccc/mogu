package fsutil

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

var ErrInvalidJSON = errors.New("invalid or ambiguous JSON")

// DecodeUnique rejects invalid UTF-8/JSON and duplicate object keys (including
// case-folded aliases) before decoding raw into dst.
func DecodeUnique(ctx context.Context, raw json.RawMessage, dst any) error {
	if err := UniqueObjects(ctx, raw); err != nil {
		return err
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return ErrInvalidJSON
	}
	return nil
}

// UniqueObjects validates that raw is valid UTF-8 JSON with no duplicate or
// case-aliased object keys up to nesting depth 256.
func UniqueObjects(ctx context.Context, raw []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return ErrInvalidJSON
	}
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
			return ErrInvalidJSON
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
					return ErrInvalidJSON
				}
			} else {
				name = string(raw[start+1 : i])
			}
			name = strings.Map(foldKey, name)
			j := len(stack) - 1
			if stack[j] == nil {
				stack[j] = make(map[string]bool)
			}
			if stack[j][name] {
				return ErrInvalidJSON
			}
			stack[j][name] = true
		}
	}
	return ctx.Err()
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

type digestWriter struct{ h hash.Hash }

func (w digestWriter) Write(p []byte) (int, error) {
	w.h.Write(bytes.TrimSuffix(p, []byte{'\n'}))
	return len(p), nil
}

// CanonicalJSONDigest hashes the structural JSON value (preserving number
// lexemes, ignoring member order and whitespace). When objectOnly is true,
// top-level non-object values (including null) fail to decode. Trailing tokens
// after the first JSON value are always rejected.
func CanonicalJSONDigest(raw []byte, objectOnly bool) ([sha256.Size]byte, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value any
	if objectOnly {
		var obj map[string]any
		if err := d.Decode(&obj); err != nil {
			return [sha256.Size]byte{}, err
		}
		if obj == nil {
			return [sha256.Size]byte{}, errors.New("expected JSON object")
		}
		value = obj
	} else {
		if err := d.Decode(&value); err != nil {
			return [sha256.Size]byte{}, err
		}
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return [sha256.Size]byte{}, errors.New("unexpected trailing JSON data")
	}
	h := sha256.New()
	if err := json.NewEncoder(digestWriter{h}).Encode(value); err != nil {
		return [sha256.Size]byte{}, err
	}
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return sum, nil
}

// DigestStrings returns the hex-encoded SHA-256 digest of the JSON-encoded string tuple.
func DigestStrings(parts ...string) string {
	b, _ := json.Marshal(parts)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
