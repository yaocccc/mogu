package sidebar

import (
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
)

func TestGroups(t *testing.T) {
	root := t.TempDir()
	alias := root + string(filepath.Separator)
	saved := []proto.Project{{Cwd: "relative"}, {Name: "First", Cwd: alias}, {Name: "Alias", Cwd: root}}
	groups := Groups("x", saved, []string{"y\x00" + root, "x\x00"}, "None")
	if len(groups) != 2 || groups[0] != (Group{"x\x00" + root, "First", root, false}) || groups[1] != (Group{"x\x00", "None", "", true}) {
		t.Fatal(groups)
	}
	for _, g := range groups {
		if !g.BelongsTo("x") || g.BelongsTo("y") {
			t.Fatalf("wrong host: %+v", g)
		}
	}
}

func TestGroupRoot(t *testing.T) {
	owner := t.TempDir()
	checkout := filepath.Join(owner, "checkout")
	projects := []proto.Project{{Cwd: owner}, {Cwd: checkout}}
	for _, tt := range []struct{ project, cwd, want string }{
		{owner, checkout, owner},
		{"", checkout, checkout},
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
