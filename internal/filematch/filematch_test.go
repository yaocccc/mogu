package filematch

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/require"
)

func TestRank(t *testing.T) {
	files := []string{"src/gitn/", "internal/gitignore.go", ".gitignore", "go.mod", "docs/指南.md"}
	tiers := []string{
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
	for _, c := range []struct {
		files []string
		query string
		want  []string
	}{
		{files, "", files},
		{files, "gitn", []string{"src/gitn/", ".gitignore", "internal/gitignore.go"}}, // exact name, then subsequences
		{files, "GITN", []string{"src/gitn/", ".gitignore", "internal/gitignore.go"}},
		{files, "指南", []string{"docs/指南.md"}},
		{files, "dz", nil},
		{files, "d指", []string{"docs/指南.md"}},               // only across the path
		{files, "src/gitn/", nil},                           // a directory's "/" is not matched
		{files, "src/g", []string{"src/gitn/"}},             // path prefix
		{files, "intgo", []string{"internal/gitignore.go"}}, // path subsequence
		{tiers, "ab", []string{"ab", "y/ab", "x/abz", "x/zab", "a_b", "a_x_b", "ab/x", "x/ab/c", "a/x/b/q"}},
		// Ties: shorter path, then code point order (the trailing "/" included).
		{[]string{"ab/", "Ab", "aab"}, "a", []string{"Ab", "ab/", "aab"}},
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
	require.That(t, slices.Equal(files, []string{"b", "a"}), files)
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

func TestTopMixedTiersAfterPruning(t *testing.T) {
	var files []string
	for i := range 12 {
		files = append(files, fmt.Sprintf("src/a_%db", i), fmt.Sprintf("src/ab/x%d", i), fmt.Sprintf("a/b/y%d", i))
	}
	files = append(files, "ab/x", "src/zab", "src/ab.go", "ab")
	full := Rank(files, "ab")
	for _, limit := range []int{8, 16} { // Only the larger menu needs the late path prefix.
		if got := Top(files, "ab", limit); !slices.Equal(got, full[:limit]) {
			t.Errorf("top %d = %q, want %q", limit, got, full[:limit])
		}
	}
}

func TestASCIIFastPathMatchesUnicodeScore(t *testing.T) {
	files := []string{
		"a", "A", "ab", "AB", "Ab/", "a_x_ab", "A_x_B_AB", "a_x_b_ab",
		"x/a_x_ab", "X/AB/c", "Ab/x", "dir/a_b", "dir/A_X_B",
		"Internal/Daemon/Backend/Codex/Native/AItems_Test.go",
		"fooK.go", "fooK.go", "docs/指南.md", "Äyyyä_Z", "A\xff/界B", ".gitignore", "src/gitn/",
	}
	reference := func(files []string, query string) []string {
		q := strings.ToLower(query)
		width := utf8.RuneCountInString(q)
		var found []match
		for _, f := range files {
			path := strings.TrimSuffix(f, "/")
			base := strings.LastIndexByte(path, '/') + 1
			tier, span := score(strings.ToLower(path[base:]), q, width)
			if span < 0 && base != 0 {
				tier, span = score(strings.ToLower(path), q, width)
				tier = max(1, tier) + 3
			}
			if span >= 0 {
				found = append(found, match{f, tier, span, utf8.RuneCountInString(path)})
			}
		}
		slices.SortFunc(found, compare)
		out := make([]string, len(found))
		for i, m := range found {
			out[i] = m.path
		}
		return out
	}
	for _, q := range []string{"a", "A", "ab", "AB", "nitg", "items", "ITEMS", "k", "K", "K", "指", "äz", "\xffb", ".", "zzzz", "a/b", "ab/c", "gitn"} {
		got := Rank(files, q)
		want := reference(files, q)
		if !slices.Equal(got, want) {
			t.Errorf("Rank(%q) = %q, want %q", q, got, want)
		}
	}
}

func BenchmarkRank(b *testing.B) {
	files := rankBenchmarkFiles()
	for b.Loop() {
		Rank(files, "nitg")
	}
}

func BenchmarkRankMixedCase(b *testing.B) {
	files := make([]string, 20000)
	for i := range files {
		files[i] = "Internal/Daemon/Backend/Codex/Native/" + string(rune('A'+i%26)) + "Items_Test.go"
	}
	for _, c := range []struct{ name, query string }{{"subseq", "nitg"}, {"substr", "items"}, {"none", "zzzz"}} {
		b.Run(c.name, func(b *testing.B) {
			for b.Loop() {
				Rank(files, c.query)
			}
		})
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

func BenchmarkTopMixedTree(b *testing.B) {
	var files []string
	for i := range 1000 {
		dir := fmt.Sprintf("internal/services/service%04d/", i)
		files = append(files, dir+"handler.go")
		for j := range 19 {
			files = append(files, fmt.Sprintf("%smodel%d.go", dir, j))
		}
	}
	for b.Loop() {
		Top(files, "hand", 80)
	}
}

func BenchmarkTop(b *testing.B) {
	files := rankBenchmarkFiles()
	for b.Loop() {
		Top(files, "items", 80)
	}
}
