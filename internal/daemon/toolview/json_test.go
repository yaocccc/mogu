package toolview

import (
	"encoding/json"
	"math"
	"strings"
	"sync"
	"testing"
)

func TestFitsBoundaryAndConcurrency(t *testing.T) {
	payload := struct {
		Title string `json:"title"`
		HTML  string `json:"html"`
		UTF8  string `json:"utf8"`
	}{
		Title: "exact-boundary",
		HTML:  "<script>&</script>",
		UTF8:  "中文😀",
	}
	marshaled, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	n := len(marshaled)
	if fits(payload, n-1) {
		t.Fatalf("fits accepted payload at limit=%d (encoded=%d)", n-1, n)
	}
	if !fits(payload, n) {
		t.Fatalf("fits rejected payload at exact limit=%d", n)
	}
	if !fits(payload, n+1) {
		t.Fatalf("fits rejected payload at limit=%d (encoded=%d)", n+1, n)
	}
	if fits(payload, 0) || fits(payload, -1) {
		t.Fatal("fits accepted non-positive limit")
	}
	if fits(math.NaN(), 1024) {
		t.Fatal("fits accepted non-marshalable NaN")
	}

	// Concurrent calls exercise fitEncoderPool under -race for both fit and reject paths.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				if !fits(payload, n) || fits(payload, n-1) {
					t.Error("inconsistent fits result")
					return
				}
			}
		})
	}
	wg.Wait()
}

func TestParseEdgeCases(t *testing.T) {
	// Escaped strings, surrogate pairs, lone surrogate, whitespace, empty containers vs null.
	raw := []byte(" \n\t {\"a\":\"x\\\"y\\\\z\",\"emoji\":\"\\uD83D\\uDE00\",\"lone\":\"\\uD800\",\"emptyObj\":{},\"emptyArr\":[],\"nilVal\":null,\"t\":true,\"f\":false,\"num\":-12.5e2} \r\n ")
	n, err := parse(raw, 4096, 64)
	if err != nil {
		t.Fatalf("parse valid json: %v", err)
	}
	if n.get("a").str() != `x"y\z` || n.get("emoji").str() != "😀" || n.get("lone").str() != "\uFFFD" {
		t.Fatalf("unescaped strings: a=%q emoji=%q lone=%q", n.get("a").str(), n.get("emoji").str(), n.get("lone").str())
	}
	if n.get("emptyObj").missing() || n.get("emptyObj").obj == nil {
		t.Fatal("empty object marked missing")
	}
	if n.get("emptyArr").missing() || n.get("emptyArr").list == nil {
		t.Fatal("empty array marked missing")
	}
	if !n.get("nilVal").missing() || string(n.get("nilVal").raw) != "null" {
		t.Fatalf("null node: missing=%v raw=%q", n.get("nilVal").missing(), n.get("nilVal").raw)
	}
	if n.get("t").scalar != true || n.get("f").scalar != false || n.get("num").scalar != json.Number("-12.5e2") {
		t.Fatalf("scalars: t=%v f=%v num=%#v", n.get("t").scalar, n.get("f").scalar, n.get("num").scalar)
	}
	if string(n.raw) != strings.TrimSpace(string(raw)) {
		t.Fatalf("trimmed root raw = %q", n.raw)
	}

	// Duplicate keys (plain, unicode-escaped alias, and null-valued first key).
	for _, dup := range []string{
		`{"a":1,"a":2}`,
		`{"a":1,"\u0061":2}`,
		`{"a":null,"a":1}`,
	} {
		if _, err := parse([]byte(dup), 4096, 64); err == nil {
			t.Errorf("accepted duplicate key: %s", dup)
		}
	}

	// Exact node count & slab boundaries (1, 16, 63, 64, 65, 128, 129).
	for _, count := range []int{1, 16, 63, 64, 65, 128, 129} {
		var b strings.Builder
		b.WriteByte('[')
		for i := range count - 1 {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte('0')
		}
		b.WriteByte(']')
		data := []byte(b.String())
		if _, err := parse(data, maxInput, count); err != nil {
			t.Errorf("rejected exact node limit %d: %v", count, err)
		}
		if _, err := parse(data, maxInput, count-1); err == nil {
			t.Errorf("accepted over node limit %d", count-1)
		}
	}

	// Exact nesting depth limit: depth 0..64 allowed (65 brackets), 66 brackets rejected.
	okDepth := []byte(strings.Repeat("[", 65) + strings.Repeat("]", 65))
	if _, err := parse(okDepth, maxInput, 256); err != nil {
		t.Fatalf("rejected max depth 64: %v", err)
	}
	tooDeep := []byte(strings.Repeat("[", 66) + strings.Repeat("]", 66))
	if _, err := parse(tooDeep, maxInput, 256); err == nil {
		t.Fatal("accepted depth 65")
	}

	// Invalid UTF-8 and trailing tokens.
	for _, bad := range [][]byte{
		[]byte(""),
		[]byte("   "),
		[]byte(`{"a":1} {}`),
		{'"', 0xff, '"'},
	} {
		if _, err := parse(bad, maxInput, 64); err == nil {
			t.Errorf("accepted invalid input %q", bad)
		}
	}
}
