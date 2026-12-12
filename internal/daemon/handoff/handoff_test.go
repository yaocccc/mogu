package handoff

import (
	"crypto/hmac"
	"crypto/sha256"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func digest(b []byte) []byte {
	h := hmac.New(sha256.New, []byte("fixture"))
	h.Write(b)
	return h.Sum(nil)
}
func TestSelection(t *testing.T) {
	r := []Record{{1, "A", "user", "任务", true, false}, {2, "A", "assistant", strings.Repeat("x", 350), true, false}, {3, "A", "user", "constraint", true, true}, {4, "B", "tool", "secret", true, false}, {5, "B", "assistant", "recent", true, false}}
	p, e := Build(r, nil, 330)
	if e != nil || len(p.Prefix) > 330 || !reflect.DeepEqual(p.Included, []Range{{1, 1}, {3, 3}, {5, 5}}) || !reflect.DeepEqual(p.Omitted, []Range{{2, 2}, {4, 4}}) || strings.Contains(p.Prefix, "secret") {
		t.Fatal(p, e)
	}
	for _, tc := range []struct {
		budget  int
		covered []Range
		err     error
	}{{1, nil, ErrBudget}, {1, []Range{{1, 5}}, nil}, {330, []Range{{3, 1}}, ErrEvidence}} {
		_, err := Build(r, tc.covered, tc.budget)
		if err != tc.err {
			t.Fatal(err)
		}
	}
}
func FuzzStrip(f *testing.F) {
	f.Add("同样标记", "\n新输入")
	f.Fuzz(func(t *testing.T, p, in string) {
		if p == "" || !utf8.ValidString(p) || !utf8.ValidString(in) {
			return
		}
		pos := Position{"op", "native", "start"}
		body, m, e := Compose(Plan{Prefix: p}, in, pos, digest)
		if e != nil || body != p+in {
			t.Fatal(e)
		}
		if v, e := Strip(body, pos, "id", &m, digest); e == nil || v != "" {
			t.Fatal("pending exposed")
		}
		m.MessageID = "id"
		if v, e := Strip(body, pos, "id", &m, digest); v != in || e != nil {
			t.Fatal("roundtrip")
		}
		for _, s := range []string{"X" + body, body + "X", body[:len(body)-1]} {
			if v, e := Strip(s, pos, "id", &m, digest); e == nil || v != "" {
				t.Fatal("tampering")
			}
		}
		if v, e := Strip(body, pos, "other", nil, nil); v != body || e != nil {
			t.Fatal("ordinary marker stripped")
		}
		pos.Target += "2"
		if v, e := Strip(body, pos, "id", &m, digest); v != "" || e == nil {
			t.Fatal("wrong target")
		}
	})
}
