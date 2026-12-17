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
	out, err := walkFiles(t.Context(), cwd, v)
	if err != nil {
		t.Fatal(err)
	}
	return fileResults(out, v)
}

func TestFilesSearchFollowsOnlyRootSymlink(t *testing.T) {
	cwd := fuzzyTree(t, "sub/main.go", "node_modules/main.go")
	other := fuzzyTree(t, "hidden.go")
	if err := os.Symlink(other, filepath.Join(cwd, "child")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "root")
	if err := os.Symlink(cwd, link); err != nil {
		t.Fatal(err)
	}
	for _, fuzzy := range []bool{true, false} {
		result := searchFiles(t, link, proto.FSFilesParams{Query: "go", Fuzzy: fuzzy})
		if !slices.Equal(result.Files, []string{"sub/main.go"}) {
			t.Errorf("fuzzy=%v root link: %v", fuzzy, result.Files)
		}
	}
}

func TestFileSearchAdmissionAndCancellation(t *testing.T) {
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
			if err := json.Unmarshal(msg.data, &f); err != nil || f.ID != id {
				t.Fatal("incorrect response id", f.ID, err)
			}
			if want == "" {
				if f.Error == nil || f.Error.Code != proto.CodeBusy {
					t.Fatal("overload was not reported", id)
				}
				return
			}
			var got proto.FSFilesResult
			if json.Unmarshal(f.Result, &got) != nil || !got.Fuzzy || !slices.Equal(got.Files, []string{want}) {
				t.Fatal("wrong search result", id, got)
			}
		default:
			t.Fatal("missing reply", id)
		}
	}
	run := search(1, cwd, "alpha")
	if run == nil || search(2, cwd, "beta") != nil || search(3, t.TempDir(), "alpha") != nil {
		t.Fatal("admission did not share or limit walks")
	}
	take(3, "")
	run()
	take(1, "alpha.go")
	take(2, "beta.go")
	if len(s.fileSlots) != 0 || len(p.fileQueries) != 0 {
		t.Fatal("completed walk left pending work")
	}
	run = search(4, cwd, "alpha")
	for id := uint64(5); id <= 20; id++ {
		if search(id, cwd, "beta") != nil {
			t.Fatal("unexpected second walk")
		}
	}
	take(4, "")
	cancel()
	run()
	if len(s.fileSlots) != 0 || len(p.out) != 0 || len(p.fileQueries) != 0 {
		t.Fatal("disconnected query retained")
	}
	if _, err := walkFiles(ctx, cwd, proto.FSFilesParams{}); !errors.Is(err, context.Canceled) {
		t.Fatal("walk ignored cancellation", err)
	}
}

func BenchmarkSearchFiles(b *testing.B) {
	root := b.TempDir()
	for d := range 100 {
		dir := filepath.Join(root, fmt.Sprintf("src-%03d", d))
		if err := os.Mkdir(dir, 0700); err != nil {
			b.Fatal(err)
		}
		for i := range 200 {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("code-%03d.go", i)), nil, 0600); err != nil {
				b.Fatal(err)
			}
		}
	}
	for _, q := range []string{"", "cdgo", "c99"} {
		b.Run("query="+q, func(b *testing.B) {
			v := proto.FSFilesParams{Query: q, Fuzzy: true, Limit: 80}
			b.ReportAllocs()
			for b.Loop() {
				paths, err := walkFiles(b.Context(), root, v)
				if err != nil {
					b.Fatal(err)
				}
				_ = fileResults(paths, v)
			}
		})
	}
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
