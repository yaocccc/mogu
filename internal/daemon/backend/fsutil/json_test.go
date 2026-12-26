package fsutil

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestCanonicalJSONDigestMatchesMarshal(t *testing.T) {
	t.Parallel()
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

	// objectOnly rejects non-object including null
	for _, bad := range []string{`[1,2]`, `null`, `"str"`, `123`, `true`, ``} {
		_, err = CanonicalJSONDigest([]byte(bad), true)
		require.Thatf(t, err != nil, "objectOnly accepted %q", bad)
	}

	// null is still valid when objectOnly is false
	nullSum, err := CanonicalJSONDigest([]byte(" null \n"), false)
	require.NoError(t, err)
	require.That(t, nullSum == sha256.Sum256([]byte("null")), "null digest mismatch")

	// Trailing whitespace is allowed, but trailing JSON values or garbage are rejected
	wsSum, err := CanonicalJSONDigest([]byte("{\"a\":1} \t\r\n "), true)
	require.NoError(t, err)
	plainSum, err := CanonicalJSONDigest([]byte(`{"a":1}`), true)
	require.NoError(t, err)
	require.That(t, wsSum == plainSum, "trailing whitespace changed digest")

	for _, objectOnly := range []bool{false, true} {
		for _, trailing := range []string{
			`{"a":1}{"b":2}`,
			`{"a":1} null`,
			`{"a":1} trailing`,
			`{"a":1},`,
		} {
			_, err = CanonicalJSONDigest([]byte(trailing), objectOnly)
			require.Thatf(t, err != nil, "accepted trailing data %q (objectOnly=%v)", trailing, objectOnly)
		}
	}
	for _, trailing := range []string{`[1]2`, `"a""b"`, `true false`, `null 0`} {
		_, err = CanonicalJSONDigest([]byte(trailing), false)
		require.Thatf(t, err != nil, "accepted trailing data %q", trailing)
	}
}

func TestDigestStrings(t *testing.T) {
	t.Parallel()
	a := DigestStrings("storage.v1", "/tmp/a")
	b := DigestStrings("storage.v1", "/tmp/a")
	c := DigestStrings("storage.v1", "/tmp/b")
	d := DigestStrings("storage.v1/tmp", "/a")
	require.That(t, len(a) == 64 && a == b && a != c && a != d, a, c, d)
}
