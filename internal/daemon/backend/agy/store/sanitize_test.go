package store

import (
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestHasNonEmptySanitizedDifferential(t *testing.T) {
	t.Parallel()
	tokens := [][]byte{
		[]byte(" "),
		[]byte("\t"),
		[]byte("\n"),
		[]byte("\r"),
		[]byte("\x00"),
		[]byte("\x7f"),
		[]byte("\x1b[31m"),
		[]byte("\x1b[0m"),
		[]byte("\x1b]0;title\x07"),
		[]byte("\x1b"),
		[]byte("\u202e"),
		[]byte("\u200b"),
		[]byte("\u00a0"), // non-breaking space (unicode.IsSpace)
		[]byte("\u3000"), // ideographic space (unicode.IsSpace)
		[]byte("a"),
		[]byte("X"),
		[]byte("世"),
		[]byte("🚀"),
		[]byte{0xff},
	}

	oracle := func(b []byte, maxBytes int, trimSpace bool) bool {
		if len(b) == 0 || !utf8.Valid(b) {
			return false
		}
		s := Sanitize(string(b), maxBytes)
		if trimSpace {
			return strings.TrimSpace(s) != ""
		}
		return s != ""
	}

	// Deterministic random combinations across diverse truncation bounds.
	rng := rand.New(rand.NewPCG(42, 99))
	bounds := []int{0, 1, 2, 3, 4, 7, 8, 16, 32, 64}
	iters := 300
	if os.Getenv("MOGU_STRESS") == "1" {
		iters = 2000
	}
	for i := range iters {
		n := rng.IntN(12)
		var buf []byte
		for range n {
			buf = append(buf, tokens[rng.IntN(len(tokens))]...)
		}
		for _, maxBytes := range bounds {
			for _, trim := range []bool{false, true} {
				got := hasNonEmptySanitized(buf, maxBytes, trim)
				want := oracle(buf, maxBytes, trim)
				if got != want {
					t.Fatalf("case %d (maxBytes=%d trim=%v buf=%q): hasNonEmptySanitized=%v want %v",
						i, maxBytes, trim, buf, got, want)
				}
			}
		}
	}
}
