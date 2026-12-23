package fsutil

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestCanonicalJSONDigestMatchesMarshal(t *testing.T) {
	cases := []string{
		`{"b":1,"a":"<tag>&x\n","nested":{"z":true,"y":[1.0,1e2,null]}}`,
		`[1,2,{"k":"v","a":"b"}]`,
		`"plain string <html&>"`,
		`{}`,
	}
	for _, raw := range cases {
		d := json.NewDecoder(bytes.NewReader([]byte(raw)))
		d.UseNumber()
		var value any
		require.NoError(t, d.Decode(&value))
		canonical, err := json.Marshal(value)
		require.NoError(t, err)
		want := sha256.Sum256(canonical)
		got, err := CanonicalJSONDigest([]byte(raw), false)
		require.NoError(t, err)
		require.Thatf(t, got == want, "digest mismatch for %s", raw)
	}
	// Key order & whitespace invariance
	a, err := CanonicalJSONDigest([]byte(`{ "b" : 1 , "a" : 2 }`), true)
	require.NoError(t, err)
	b, err := CanonicalJSONDigest([]byte(`{"a":2,"b":1}`), true)
	require.NoError(t, err)
	require.That(t, a == b, "key order/whitespace changed digest")

	// objectOnly rejects non-object
	_, err = CanonicalJSONDigest([]byte(`[1,2]`), true)
	require.That(t, err != nil, "objectOnly accepted array")
}
