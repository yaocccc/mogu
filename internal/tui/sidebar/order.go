// Package sidebar defines session list rules independent of terminal layout,
// connections and editor state.
package sidebar

import (
	"cmp"
	"sort"
)

// Order describes a row in a single projection, not a persisted timestamp.
// StartedAt and PendingAt apply only during an active first turn.
type Order struct {
	ID         string
	LastUserAt int64
	StartedAt  int64
	PendingAt  int64
	Live       int // discovery order, independent of history publication
}

// Sort places dated rows newest first. Keep thread or discovery order
// for undated rows, even when their IDs or last reply times differ.
func Sort[T any](rows []T, order func(*T) Order) {
	if len(rows) > 1 {
		sort.SliceStable(rows, func(i, j int) bool {
			return before(order(&rows[i]), order(&rows[j]))
		})
	}
}

func before(a, b Order) bool {
	x := cmp.Or(a.LastUserAt, a.StartedAt, a.PendingAt)
	y := cmp.Or(b.LastUserAt, b.StartedAt, b.PendingAt)
	if x == 0 && y == 0 {
		return false
	}
	return x > y || x == y && a.ID < b.ID
}

// SortWorking inserts sends into the live feed without letting later timer
// updates reorder unconfirmed work. This isn't a single comparison sort:
// timers may run opposite to discovery order. Move whole rows so their
// action targets always follow them.
func SortWorking[T any](rows []T, order func(*T) Order) {
	if len(rows) < 2 {
		return
	}
	var sent, live []T
	for i := range rows {
		key := order(&rows[i])
		if key.LastUserAt != 0 || key.PendingAt != 0 {
			sent = append(sent, rows[i])
		} else {
			live = append(live, rows[i])
		}
	}
	Sort(sent, order)
	if len(live) > 1 {
		sort.SliceStable(live, func(i, j int) bool {
			return order(&live[i]).Live < order(&live[j]).Live
		})
	}
	n := 0
	for i := range live {
		key := order(&live[i])
		for len(sent) > 0 && before(order(&sent[0]), key) {
			rows[n] = sent[0]
			sent = sent[1:]
			n++
		}
		rows[n] = live[i]
		n++
	}
	copy(rows[n:], sent)
}
