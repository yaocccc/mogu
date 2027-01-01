// Package sidebar defines session list rules independent of the terminal,
// connections and editor state.
package sidebar

import (
	"cmp"
	"sort"
)

// Order is a display key. StartedAt and PendingAt are only supplied for
// active first turns. Live is discovery order, not history publication order.
type Order struct {
	ID         string
	LastUserAt int64
	StartedAt  int64
	PendingAt  int64
	Live       int
}

// HasSend includes a pending local echo, but not a working timer alone.
func (o Order) HasSend() bool { return o.LastUserAt != 0 || o.PendingAt != 0 }

func (o Order) at() int64 { return cmp.Or(o.LastUserAt, o.StartedAt, o.PendingAt) }

func before(a, b Order) bool {
	x, y := a.at(), b.at()
	if x == 0 && y == 0 {
		return false // retain thread or discovery order for undated rows
	}
	return x > y || x == y && a.ID < b.ID
}

// Sort moves whole rows so their action targets follow them.
func Sort[T any](rows []T, key func(*T) Order) {
	sort.SliceStable(rows, func(i, j int) bool {
		return before(key(&rows[i]), key(&rows[j]))
	})
}

// AppendWorking sorts each partition in place and inserts sends into the
// live feed. Timers can run opposite to discovery order, so this isn't a
// single comparison sort. A live row wins an exact tie with a send.
func AppendWorking[T any](dst, sent, live []T, key func(*T) Order) []T {
	Sort(sent, key)
	sort.SliceStable(live, func(i, j int) bool {
		return key(&live[i]).Live < key(&live[j]).Live
	})
	for i := range live {
		for len(sent) > 0 && before(key(&sent[0]), key(&live[i])) {
			dst = append(dst, sent[0])
			sent = sent[1:]
		}
		dst = append(dst, live[i])
	}
	return append(dst, sent...)
}
