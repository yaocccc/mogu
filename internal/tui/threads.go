package tui

import (
	"path/filepath"
	"sort"
)

// threadRow retains the input index so presentation never changes action
// targets. Ported from pi-goui internal/core/session/threads.go; Mogu knows
// the parent only by file (proto.SessionSummary.ParentFile), so the fork
// source-ID check of the original is not applied.
type threadRow struct{ index, depth int }

// threadRows groups parents before descendants, with families and siblings
// ordered by their most recent activity. Missing or ambiguous parents are roots.
func threadRows(paths, parents []string, modified []int64) []threadRow {
	n := len(paths)
	parent, colors, recent := make([]int, n), make([]uint8, n), make([]int64, n)
	byPath := map[string]int{}
	clean := func(p string) string {
		if p == "" {
			return ""
		}
		return filepath.Clean(p)
	}
	for i, p := range paths {
		parent[i] = -1
		recent[i] = modified[i]
		p = clean(p)
		if p == "" {
			continue
		}
		if _, ok := byPath[p]; ok {
			byPath[p] = -1
		} else {
			byPath[p] = i
		}
	}
	for i := range paths {
		if parents[i] == "" {
			continue
		}
		p, ok := byPath[clean(parents[i])]
		if !ok || p < 0 || p == i {
			continue
		}
		parent[i] = p
	}
	// Break cycles iteratively; even corrupt/deep histories keep every row.
	for start := range paths {
		var path []int
		at := start
		for at >= 0 && colors[at] == 0 {
			colors[at] = 1
			path = append(path, at)
			at = parent[at]
		}
		if at >= 0 && colors[at] == 1 {
			parent[at] = -1
		}
		for _, i := range path {
			colors[i] = 2
		}
	}
	children := make([][]int, n)
	var roots []int
	for i, p := range parent {
		if p < 0 {
			roots = append(roots, i)
		} else {
			children[p] = append(children[p], i)
		}
	}
	var order []int
	stack := append([]int(nil), roots...)
	for len(stack) > 0 {
		i := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		order = append(order, i)
		stack = append(stack, children[i]...)
	}
	for j := len(order) - 1; j >= 0; j-- {
		i := order[j]
		if p := parent[i]; p >= 0 && recent[i] > recent[p] {
			recent[p] = recent[i]
		}
	}
	less := func(rows []int) {
		sort.SliceStable(rows, func(i, j int) bool { return recent[rows[i]] > recent[rows[j]] })
	}
	less(roots)
	for _, rows := range children {
		less(rows)
	}
	pending := make([]threadRow, 0, n)
	for i := len(roots) - 1; i >= 0; i-- {
		pending = append(pending, threadRow{index: roots[i]})
	}
	result := make([]threadRow, 0, n)
	for len(pending) > 0 {
		row := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		result = append(result, row)
		for j := len(children[row.index]) - 1; j >= 0; j-- {
			pending = append(pending, threadRow{index: children[row.index][j], depth: row.depth + 1})
		}
	}
	return result
}
