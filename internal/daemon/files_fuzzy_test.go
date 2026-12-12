package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
)

func fuzzyTree(t *testing.T, paths ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, p := range paths {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func searchFiles(t *testing.T, cwd string, v proto.FSFilesParams) proto.FSFilesResult {
	t.Helper()
	out, err := filesIn(cwd, v)
	if err != nil {
		t.Fatal(err)
	}
	return out.(proto.FSFilesResult)
}

func TestFilesFuzzy(t *testing.T) {
	// Weak matches ("a/...") come before the best one ("b/gitn") in walk order.
	cwd := fuzzyTree(t, "a/g/i/t/n.txt", "a/gxixtxn.go", "b/gitn", ".gitignore",
		".git/gitn", "node_modules/gitn", "src/main.go")

	got := searchFiles(t, cwd, proto.FSFilesParams{Query: "gitn", Fuzzy: true})
	if !got.Fuzzy || !slices.Equal(got.Files, []string{"b/gitn", ".gitignore", "a/gxixtxn.go", "a/g/i/t/n.txt"}) {
		t.Fatalf("%+v", got)
	}

	// Ranked before the limit: the best matches survive the cut.
	got = searchFiles(t, cwd, proto.FSFilesParams{Query: "GITN", Fuzzy: true, Limit: 2})
	if !slices.Equal(got.Files, []string{"b/gitn", ".gitignore"}) {
		t.Fatalf("%+v", got)
	}

	// Skipped directories stay skipped; no match is an empty list.
	got = searchFiles(t, cwd, proto.FSFilesParams{Query: "zzz", Fuzzy: true})
	if got.Files == nil || len(got.Files) != 0 || !got.Fuzzy {
		t.Fatalf("%+v", got)
	}

	// An empty query keeps walk order, stops at the limit and echoes fuzzy.
	got = searchFiles(t, cwd, proto.FSFilesParams{Fuzzy: true, Limit: 3})
	want := searchFiles(t, cwd, proto.FSFilesParams{Limit: 3})
	if !got.Fuzzy || want.Fuzzy || len(got.Files) != 3 || !slices.Equal(got.Files, want.Files) {
		t.Fatalf("%+v vs %+v", got, want)
	}
}

func TestFilesSubstringUnchanged(t *testing.T) {
	cwd := fuzzyTree(t, ".gitignore", "b/gitn", "node_modules/gitn")
	got := searchFiles(t, cwd, proto.FSFilesParams{Query: "gitn"})
	if got.Fuzzy || !slices.Equal(got.Files, []string{"b/gitn"}) {
		t.Fatalf("%+v", got)
	}
	got = searchFiles(t, cwd, proto.FSFilesParams{Query: "B/G"})
	if !slices.Equal(got.Files, []string{"b/gitn"}) {
		t.Fatalf("%+v", got)
	}
}
