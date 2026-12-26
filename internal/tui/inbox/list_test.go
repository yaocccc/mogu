package inbox

import (
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
)

func TestListPriority(t *testing.T) {
	rows := []render.SessionRow{
		{Name: "A", Status: "working"}, {Status: "idle"},
		{Name: "B", Status: "done", Selected: true}, {Status: "unknown"},
		{Name: "C", Status: "input"}, {Name: "D", Status: "error"},
		{Name: "E", Status: "input"}, {Name: "F", Status: "working"},
	}
	before := slices.Clone(rows)
	want := []Entry{
		{Index: 4, Label: "Waiting for you · C"},
		{Index: 6, Label: "Waiting for you · E"},
		{Index: 5, Label: "Error · D"},
		{Index: 2, Label: "Unread · B"},
		{Index: 0, Label: "In progress · A"},
		{Index: 7, Label: "In progress · F"},
	}
	if got := List(rows, i18n.English); !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if !slices.Equal(rows, before) {
		t.Fatal("List changed the source rows")
	}
}

func TestListLocalizedAndClean(t *testing.T) {
	rows := []render.SessionRow{
		{Status: "input", Name: "\x1b[31mFix\x1b[0m\nlogin", Host: "dev\a", Project: "my\tapp", Elapsed: "2m\x1b[0m"},
		{Status: "error", Name: "Build", Project: "app"},
		{Status: "done", Name: "Tests", Host: "dev"},
		{Status: "working", Name: "Review"},
	}
	want := []Entry{
		{0, "待回复 · Fix login", "dev · my app", "2m"},
		{1, "异常 · Build", "app", ""},
		{2, "未读 · Tests", "dev", ""},
		{3, "进行中 · Review", "", ""},
	}
	if got := List(rows, i18n.Chinese); !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}
