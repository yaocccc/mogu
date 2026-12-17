package handoff

import (
	"crypto/hmac"
	"crypto/sha256"
	"testing"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/require"
)

func digest(b []byte) []byte {
	h := hmac.New(sha256.New, []byte("fixture"))
	h.Write(b)
	return h.Sum(nil)
}

func FuzzStrip(f *testing.F) {
	f.Add("同样标记", "\n新输入")
	f.Fuzz(func(t *testing.T, p, in string) {
		if p == "" || !utf8.ValidString(p) || !utf8.ValidString(in) {
			return
		}
		pos := Position{"op", "native", "start"}
		body := p + in
		m := Mapping{Position: pos, PrefixBytes: len(p),
			PrefixMAC: [32]byte(digest([]byte("prefix\x00" + p))),
			InputMAC:  [32]byte(digest([]byte("input\x00" + in))),
		}
		v, e := Strip(body, pos, "id", &m, digest)
		require.That(t, e != nil && v == "", "pending exposed")
		m.MessageID = "id"
		v, e = Strip(body, pos, "id", &m, digest)
		require.That(t, v == in && e == nil, "roundtrip")
		for _, s := range []string{"X" + body, body + "X", body[:len(body)-1]} {
			v, e := Strip(s, pos, "id", &m, digest)
			require.That(t, e != nil && v == "", "tampering")
		}
		v, e = Strip(body, pos, "other", nil, nil)
		require.That(t, v == body && e == nil, "ordinary marker stripped")
		pos.Target += "2"
		v, e = Strip(body, pos, "id", &m, digest)
		require.That(t, v == "" && e != nil, "wrong target")
	})
}
