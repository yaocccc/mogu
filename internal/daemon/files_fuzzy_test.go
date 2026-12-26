package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func fuzzyTree(t *testing.T, paths ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, p := range paths {
		full := filepath.Join(dir, p)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, nil, 0o644))
	}
	return dir
}

func searchFiles(t *testing.T, cwd string, v proto.FSFilesParams) proto.FSFilesResult {
	t.Helper()
	out, err := walkFiles(t.Context(), cwd, v)
	require.NoError(t, err)
	return fileResults(out, v)
}

func TestFilesSearchFollowsOnlyRootSymlink(t *testing.T) {
	t.Parallel()
	cwd := fuzzyTree(t, "sub/main.go", "node_modules/main.go")
	other := fuzzyTree(t, "hidden.go")
	require.NoError(t, os.Symlink(other, filepath.Join(cwd, "child")))
	link := filepath.Join(t.TempDir(), "root")
	require.NoError(t, os.Symlink(cwd, link))
	for _, fuzzy := range []bool{true, false} {
		result := searchFiles(t, link, proto.FSFilesParams{Query: "go", Fuzzy: fuzzy})
		if !slices.Equal(result.Files, []string{"sub/main.go"}) {
			t.Errorf("fuzzy=%v root link: %v", fuzzy, result.Files)
		}
	}
}

func TestFileSearchAdmissionAndCancellation(t *testing.T) {
	t.Parallel()
	cwd := fuzzyTree(t, "alpha.go", "beta.go")
	s := &Server{fileSlots: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := &peer{ctx: ctx, cancel: cancel, out: make(chan outgoing, 32)}
	search := func(id uint64, root, q string) func() {
		return s.fileSearchJob(p, root, fileQuery{id, proto.FSFilesParams{Fuzzy: true, Query: q, Limit: 1}})
	}
	take := func(id uint64, want string) {
		t.Helper()
		select {
		case msg := <-p.out:
			var f proto.Frame
			err := json.Unmarshal(msg.data, &f)
			require.That(t, err == nil && f.ID == id, "incorrect response id", f.ID, err)
			if want == "" {
				require.That(t, f.Error != nil && f.Error.Code == proto.CodeBusy, "overload was not reported", id)
				return
			}
			var got proto.FSFilesResult
			require.That(t, json.Unmarshal(f.Result, &got) == nil && got.Fuzzy && slices.Equal(got.Files, []string{want}), "wrong search result", id, got)
		default:
			t.Fatal("missing reply", id)
		}
	}
	run := search(1, cwd, "alpha")
	require.That(t, run != nil && search(2, cwd, "beta") == nil && search(3, t.TempDir(), "alpha") == nil, "admission did not share or limit walks")
	take(3, "")
	run()
	take(1, "alpha.go")
	take(2, "beta.go")
	require.That(t, len(s.fileSlots) == 0 && len(p.fileQueries) == 0, "completed walk left pending work")
	run = search(4, cwd, "alpha")
	for id := uint64(5); id <= 20; id++ {
		require.That(t, search(id, cwd, "beta") == nil, "unexpected second walk")
	}
	take(4, "")
	cancel()
	run()
	require.That(t, len(s.fileSlots) == 0 && len(p.out) == 0 && len(p.fileQueries) == 0, "disconnected query retained")
	_, err := walkFiles(ctx, cwd, proto.FSFilesParams{})
	require.That(t, errors.Is(err, context.Canceled), "walk ignored cancellation", err)
}

func BenchmarkSearchFiles(b *testing.B) {
	root := b.TempDir()
	for d := range 100 {
		dir := filepath.Join(root, fmt.Sprintf("src-%03d", d))
		require.NoError(b, os.Mkdir(dir, 0700))
		for i := range 200 {
			require.NoError(b, os.WriteFile(filepath.Join(dir, fmt.Sprintf("code-%03d.go", i)), nil, 0600))
		}
	}
	for _, q := range []string{"", "cdgo", "c99"} {
		b.Run("query="+q, func(b *testing.B) {
			v := proto.FSFilesParams{Query: q, Fuzzy: true, Limit: 80}
			b.ReportAllocs()
			for b.Loop() {
				paths, err := walkFiles(b.Context(), root, v)
				require.NoError(b, err)
				_ = fileResults(paths, v)
			}
		})
	}
}

func TestFilesFuzzy(t *testing.T) {
	t.Parallel()
	// Weak matches ("a/...") come before the best one ("b/gitn") in walk order.
	cwd := fuzzyTree(t, "a/g/i/t/n.txt", "a/gxixtxn.go", "b/gitn", ".gitignore",
		".git/gitn", "node_modules/gitn", "src/main.go")

	got := searchFiles(t, cwd, proto.FSFilesParams{Query: "gitn", Fuzzy: true})
	require.Thatf(t, got.Fuzzy && slices.Equal(got.Files, []string{"b/gitn", ".gitignore", "a/gxixtxn.go", "a/g/i/t/n.txt"}), "%+v", got)

	// Ranked before the limit: the best matches survive the cut.
	got = searchFiles(t, cwd, proto.FSFilesParams{Query: "GITN", Fuzzy: true, Limit: 2})
	require.Thatf(t, slices.Equal(got.Files, []string{"b/gitn", ".gitignore"}), "%+v", got)

	// Skipped directories stay skipped; no match is an empty list.
	got = searchFiles(t, cwd, proto.FSFilesParams{Query: "zzz", Fuzzy: true})
	require.Thatf(t, got.Files != nil && len(got.Files) == 0 && got.Fuzzy, "%+v", got)

	// An empty query keeps walk order, stops at the limit and echoes fuzzy.
	got = searchFiles(t, cwd, proto.FSFilesParams{Fuzzy: true, Limit: 3})
	want := searchFiles(t, cwd, proto.FSFilesParams{Limit: 3})
	require.Thatf(t, got.Fuzzy && !want.Fuzzy && len(got.Files) == 3 && slices.Equal(got.Files, want.Files), "%+v vs %+v", got, want)
}

func TestFilesSubstringUnchanged(t *testing.T) {
	t.Parallel()
	cwd := fuzzyTree(t, ".gitignore", "b/gitn", "node_modules/gitn")
	got := searchFiles(t, cwd, proto.FSFilesParams{Query: "gitn"})
	require.Thatf(t, !got.Fuzzy && slices.Equal(got.Files, []string{"b/gitn"}), "%+v", got)
	got = searchFiles(t, cwd, proto.FSFilesParams{Query: "B/G"})
	require.Thatf(t, slices.Equal(got.Files, []string{"b/gitn"}), "%+v", got)
}
