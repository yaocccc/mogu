package sidebar

import (
	"slices"
	"testing"
)

func TestSort(t *testing.T) {
	rows := []Order{
		{ID: "z"}, {ID: "a"}, // undated imports retain thread order
		{ID: "confirmed", LastUserAt: 10, StartedAt: 90, PendingAt: 80},
		{ID: "timer", StartedAt: 20, PendingAt: 70},
		{ID: "pending", PendingAt: 30},
		{ID: "b", LastUserAt: 20},
	}
	Sort(rows, func(row *Order) Order { return *row })
	checkIDs(t, rows, "pending", "b", "timer", "confirmed", "z", "a")
}

func TestSortWorking(t *testing.T) {
	// Input is in publication order. First and second must retain discovery
	// order despite opposite timers; the local echo is a send, not a timer.
	rows := []Order{
		{ID: "second", StartedAt: 50, Live: 1},
		{ID: "old", LastUserAt: 5},
		{ID: "third", StartedAt: 10, Live: 2},
		{ID: "local", PendingAt: 15, Live: 3},
		{ID: "first", StartedAt: 20, Live: 0},
		{ID: "new", LastUserAt: 30},
	}
	SortWorking(rows, func(row *Order) Order { return *row })
	checkIDs(t, rows, "new", "first", "second", "local", "third", "old")
}

func TestSortWorkingSingleSource(t *testing.T) {
	key := func(row *Order) Order { return *row }
	rows := []Order{{ID: "later", StartedAt: 40, Live: 1}, {ID: "first", StartedAt: 10}}
	SortWorking(rows, key)
	checkIDs(t, rows, "first", "later")
	rows = []Order{{ID: "old", LastUserAt: 10}, {ID: "new", PendingAt: 20}}
	SortWorking(rows, key)
	checkIDs(t, rows, "new", "old")
}

func TestSortWorkingTies(t *testing.T) {
	// Equal IDs can come from different hosts. Preserve the original target
	// of each row and let a live row win a tie with an inserted send.
	type item struct {
		Order
		host string
	}
	rows := []item{
		{Order{ID: "same", LastUserAt: 4}, "one"},
		{Order{ID: "same", StartedAt: 4}, "two"},
		{Order{ID: "same", LastUserAt: 4}, "three"},
	}
	SortWorking(rows, func(row *item) Order { return row.Order })
	if rows[0].host != "two" || rows[1].host != "one" || rows[2].host != "three" {
		t.Fatalf("unstable ties: %+v", rows)
	}
}

func checkIDs(t *testing.T, rows []Order, want ...string) {
	t.Helper()
	var got []string
	for _, row := range rows {
		got = append(got, row.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
