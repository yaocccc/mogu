package fsutil

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
)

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
