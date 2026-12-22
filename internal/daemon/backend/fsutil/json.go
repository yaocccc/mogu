package fsutil

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
)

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
	canonical, err := json.Marshal(value)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	return sha256.Sum256(canonical), nil
}
