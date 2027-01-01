package sidebar

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
)

func TestProjectRoots(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "nested")
	saved := []proto.Project{
		{Cwd: "relative"}, {Name: "First", Cwd: root + string(filepath.Separator)},
		{Name: "Nested", Cwd: nested}, {Name: "Alias", Cwd: root, LastUsed: 99},
	}
	var got []proto.Project
	for name, dir := range ProjectRoots(saved) {
		got = append(got, proto.Project{Name: name, Cwd: dir})
	}
	want := []proto.Project{{Name: "First", Cwd: root}, {Name: "Nested", Cwd: nested}}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestGroupRoot(t *testing.T) {
	owner := t.TempDir()
	checkout := filepath.Join(owner, "checkout")
	projects := []proto.Project{{Cwd: owner + string(filepath.Separator)}, {Cwd: checkout}}
	for _, tt := range []struct{ project, cwd, want string }{
		{owner, checkout, owner},
		{"", checkout + string(filepath.Separator), checkout},
		{filepath.Join(owner, "removed"), checkout, ""},
		{"", filepath.Join(checkout, "nested"), ""},
		{"relative", checkout, ""},
	} {
		row := proto.SessionSummary{ProjectCwd: tt.project, Cwd: tt.cwd}
		if got := GroupRoot(projects, row); got != tt.want {
			t.Errorf("project=%q cwd=%q: got %q, want %q", tt.project, tt.cwd, got, tt.want)
		}
	}
}
