package fsutil

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"hash"
)

type digestWriter struct{ h hash.Hash }

func (w digestWriter) Write(p []byte) (int, error) {
	w.h.Write(bytes.TrimSuffix(p, []byte{'\n'}))
	return len(p), nil
}

// CanonicalJSONDigest hashes the structural JSON value (preserving number
// lexemes, ignoring member order and whitespace). When objectOnly is true,
// top-level non-object values fail to decode.
func CanonicalJSONDigest(raw []byte, objectOnly bool) ([sha256.Size]byte, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value any
	var err error
	if objectOnly {
		var obj map[string]any
		err = d.Decode(&obj)
		value = obj
	} else {
		err = d.Decode(&value)
	}
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	h := sha256.New()
	if err := json.NewEncoder(digestWriter{h}).Encode(value); err != nil {
		return [sha256.Size]byte{}, err
	}
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return sum, nil
}
