package native

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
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
	if !utf8.Valid(raw) {
		return driver.ErrHistory
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var visit func(int) error
	visit = func(depth int) error {
		if depth > 256 {
			return driver.ErrHistory
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		v, err := d.Token()
		if err != nil {
			return driver.ErrHistory
		}
		delim, ok := v.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				k, e := d.Token()
				if e != nil {
					return driver.ErrHistory
				}
				s, ok := k.(string)
				if !ok {
					return driver.ErrHistory
				}
				s = strings.ToLower(s)
				if seen[s] {
					return driver.ErrHistory
				}
				seen[s] = true
				if e = visit(depth + 1); e != nil {
					return e
				}
			}
		case '[':
			for d.More() {
				if err := visit(depth + 1); err != nil {
					return err
				}
			}
		default:
			return driver.ErrHistory
		}
		if _, err = d.Token(); err != nil {
			return driver.ErrHistory
		}
		return nil
	}
	if err := visit(0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return driver.ErrHistory
	}
	return nil
}
