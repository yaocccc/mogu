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

func TestAppendWorking(t *testing.T) {
	// History publication and working timers both disagree with discovery
	// order. Neither should swap the first two live targets.
	rows := []Order{
		{ID: "second", StartedAt: 50, Live: 1},
		{ID: "old", LastUserAt: 5},
		{ID: "third", StartedAt: 10, Live: 2},
		{ID: "local", PendingAt: 15, Live: 3},
		{ID: "first", StartedAt: 20, Live: 0},
		{ID: "new", LastUserAt: 30},
	}
	var sent, live []Order
	for _, row := range rows {
		if row.HasSend() {
			sent = append(sent, row)
		} else {
			live = append(live, row)
		}
	}
	key := func(row *Order) Order { return *row }
	got := AppendWorking([]Order{{ID: "heading"}}, sent, live, key)
	checkIDs(t, got, "heading", "new", "first", "second", "local", "third", "old")
}

func TestWorkingTiesKeepTargets(t *testing.T) {
	type item struct {
		Order
		host string
	}
	sent := []item{
		{Order{ID: "same", LastUserAt: 4}, "one"},
		{Order{ID: "same", LastUserAt: 4}, "two"},
	}
	live := []item{{Order{ID: "same", StartedAt: 4}, "three"}}
	rows := AppendWorking(nil, sent, live, func(row *item) Order { return row.Order })
	if len(rows) != 3 || rows[0].host != "three" || rows[1].host != "one" || rows[2].host != "two" {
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
