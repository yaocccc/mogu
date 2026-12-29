package filematch

import (
	"slices"
	"testing"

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

func TestTop(t *testing.T) {
	// Several batches of ties, then stronger matches late in walk order.
	files := []string{
		"src/gitn/", "internal/gitignore.go", ".gitignore", "go.mod", "docs/指南.md",
		"ab/x", "a/x/b", "ab/y", "ab/z", "a/b", "a_b", "aXb", "a界b", "a_b/",
		"x/zab", "x/abz", "z/ab", "y/ab", "x/ab", "ab", "AB",
	}
	for _, q := range []string{"", "gitn", "ab", "a", "zzz"} {
		full := Rank(files, q)
		for limit := range len(files) + 3 {
			require.That(t, slices.Equal(Top(files, q, limit), full[:min(limit, len(full))]), q, limit)
		}
	}
}
