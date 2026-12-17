package filematch

import (
	"slices"
	"testing"
)

func TestRank(t *testing.T) {
	files := []string{"src/gitn/", "internal/gitignore.go", ".gitignore", "go.mod", "docs/指南.md"}
	for _, c := range []struct {
		query string
		want  []string
	}{
		{"", files},
		{"gitn", []string{"src/gitn/", ".gitignore", "internal/gitignore.go"}}, // exact name, then subsequences
		{"GITN", []string{"src/gitn/", ".gitignore", "internal/gitignore.go"}},
		{"指南", []string{"docs/指南.md"}},
		{"dz", nil},
		{"d指", []string{"docs/指南.md"}},               // only across the path
		{"src/gitn/", nil},                           // a directory's "/" is not matched
		{"src/g", []string{"src/gitn/"}},             // path prefix
		{"intgo", []string{"internal/gitignore.go"}}, // path subsequence
	} {
		if got := Rank(files, c.query); !slices.Equal(got, c.want) {
			t.Errorf("Rank(%q) = %q, want %q", c.query, got, c.want)
		}
	}
}

func TestRankTiers(t *testing.T) {
	files := []string{
		"x/ab/c",  // path contains
		"ab/x",    // path prefix
		"a_x_b",   // name subsequence, span 4
		"a_b",     // name subsequence, span 2
		"x/zab",   // name contains
		"x/abz",   // name prefix
		"y/ab",    // name exact, longer
		"ab",      // name exact
		"a/x/b/q", // path subsequence
	}
	want := []string{"ab", "y/ab", "x/abz", "x/zab", "a_b", "a_x_b", "ab/x", "x/ab/c", "a/x/b/q"}
	if got := Rank(files, "ab"); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	// Ties: shorter path, then code point order (the trailing "/" included).
	if got, want := Rank([]string{"ab/", "Ab", "aab"}, "a"), []string{"Ab", "ab/", "aab"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRankUnicodeAndInvalidUTF8(t *testing.T) {
	for _, c := range []struct {
		files []string
		query string
		want  []string
	}{
		// Measure spans in runes, not bytes, and keep the first start even
		// when a later start would give a narrower subsequence.
		{[]string{"Äyyyä_Z", "a/Ä__Z", "Ä界Z"}, "äz", []string{"Ä界Z", "a/Ä__Z", "Äyyyä_Z"}},
		// Malformed bytes are treated as replacement runes for matching,
		// without changing the returned path or its original tie order.
		{[]string{"�b", "\xffb", "a/�界b", "\xff_b"}, "\xffb", []string{"�b", "\xffb", "\xff_b", "a/�界b"}},
		{[]string{"A\xff/界B", "A�/界B", "A/界B"}, "a\xffb", []string{"A�/界B", "A\xff/界B"}},
	} {
		if got := Rank(c.files, c.query); !slices.Equal(got, c.want) {
			t.Errorf("Rank(%q, %q) = %q, want %q", c.files, c.query, got, c.want)
		}
	}
}

func TestRankDoesNotChangeInput(t *testing.T) {
	files := []string{"b", "a"}
	Rank(files, "")[0] = "x"
	Rank(files, "a")
	if !slices.Equal(files, []string{"b", "a"}) {
		t.Fatal(files)
	}
}

// A client narrows an earlier complete answer; it must equal asking anew.
func TestRankNarrowsLikeDirectQuery(t *testing.T) {
	files := []string{".gitignore", "go.mod", "src/gitn/", "Git/NOTES.md", "a/g/i/t/n", "tig", "internal/gitignore.go"}
	for _, q := range []string{"gitn", "gn", "src/g", "ign"} {
		for i := 1; i < len(q); i++ {
			if got, want := Rank(Rank(files, q[:i]), q), Rank(files, q); !slices.Equal(got, want) {
				t.Errorf("narrow %q to %q = %q, want %q", q[:i], q, got, want)
			}
		}
	}
}

func rankBenchmarkFiles() []string {
	files := make([]string, 20000)
	for i := range files {
		files[i] = "internal/daemon/backend/codex/native/" + string(rune('a'+i%26)) + "items_test.go"
	}
	return files
}

func TestTopMatchesFullRanking(t *testing.T) {
	files := append(rankBenchmarkFiles(), "items", "items/", "ITEMS.go", "项目/items.go", "src/指南.md")
	for _, query := range []string{"", "items", "itm", "zitems", "指南", "zzz"} {
		full := Rank(files, query)
		for _, limit := range []int{0, 1, 16, 32, 33, 80, 2000, len(files) + 1} {
			got := Top(files, query, limit)
			if !slices.Equal(got, full[:min(limit, len(full))]) {
				t.Errorf("top %d for %q differs from complete ranking", limit, query)
			}
		}
	}
}

func BenchmarkRank(b *testing.B) {
	files := rankBenchmarkFiles()
	for b.Loop() {
		Rank(files, "nitg")
	}
}

func BenchmarkRankSelectivity(b *testing.B) {
	files := rankBenchmarkFiles()
	for _, c := range []struct{ name, query string }{{"none", "zzzz"}, {"sparse", "zitems"}, {"all", "items"}, {"unicode", "指"}} {
		b.Run(c.name, func(b *testing.B) {
			for b.Loop() {
				Rank(files, c.query)
			}
		})
	}
}
