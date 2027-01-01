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

// Sort by index: callers can carry large rows with action targets.
type rowOrder[T any] struct {
	rows      []T
	order     func(*T) Order
	discovery bool
}

func (s rowOrder[T]) Len() int      { return len(s.rows) }
func (s rowOrder[T]) Swap(i, j int) { s.rows[i], s.rows[j] = s.rows[j], s.rows[i] }
func (s rowOrder[T]) Less(i, j int) bool {
	a, b := s.order(&s.rows[i]), s.order(&s.rows[j])
	if s.discovery {
		return a.Live < b.Live
	}
	return before(a, b)
}

// Sort places dated rows newest first. Keep thread or discovery order
// for undated rows, even when their IDs or last reply times differ.
func Sort[T any](rows []T, order func(*T) Order) {
	if len(rows) > 1 {
		sort.Stable(rowOrder[T]{rows: rows, order: order})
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

func (o Order) sent() bool { return o.LastUserAt != 0 || o.PendingAt != 0 }

func sortLive[T any](rows []T, order func(*T) Order) {
	if len(rows) > 1 {
		sort.Stable(rowOrder[T]{rows: rows, order: order, discovery: true})
	}
}

// SortWorking inserts sends into the live feed without letting later timer
// updates reorder unconfirmed work. This isn't a single comparison sort:
// timers may run opposite to discovery order. Move whole rows so their
// action targets always follow them.
func SortWorking[T any](rows []T, order func(*T) Order) {
	if len(rows) < 2 {
		return
	}
	// Most feeds need just one order. Only a mix needs scratch rows.
	nSent := 0
	for i := range rows {
		if order(&rows[i]).sent() {
			nSent++
		}
	}
	switch nSent {
	case 0:
		sortLive(rows, order)
		return
	case len(rows):
		Sort(rows, order)
		return
	}

	// The two partitions share one allocation but never overlap.
	buf := make([]T, len(rows))
	sent, live := buf[:0:nSent], buf[nSent:nSent]
	for i := range rows {
		if order(&rows[i]).sent() {
			sent = append(sent, rows[i])
		} else {
			live = append(live, rows[i])
		}
	}
	Sort(sent, order)
	sortLive(live, order)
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
