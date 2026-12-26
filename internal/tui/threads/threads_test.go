package threads

import (
	"slices"
	"testing"
)

func TestBranchEnteringCycle(t *testing.T) {
	t.Parallel()
	// After breaking A → B → A at A, a later child of B still belongs to A.
	got := Order([]Node{{Path: "a", Parent: "b"}, {Path: "b", Parent: "a"}, {Path: "c", Parent: "b"}})
	if want := []Row{{0, 0}, {1, 1}, {2, 2}}; !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}
