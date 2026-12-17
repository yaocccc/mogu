// Package threads orders session summaries without reading session files.
// Ported from pi-goui internal/core/session/threads.go.
package threads

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"
)

// Node uses opaque keys or paths. SourceID, when known, must match the
// parent's native ID before the edge can be used.
type Node struct {
	Path, Parent string
	ID, SourceID string
	Modified     int64
}

// Row retains the input index so reordering never changes action targets.
type Row struct{ Index, Depth int }

// Order lists each parent before its descendants, sorting families and
// siblings by their most recent activity. Missing or ambiguous parents
// are roots. All traversals are iterative, including for corrupt histories.
func Order(nodes []Node) []Row {
	n := len(nodes)
	byPath := make(map[string]int, n)
	for i, v := range nodes {
		if v.Path == "" {
			continue
		}
		key := filepath.Clean(v.Path)
		if _, seen := byPath[key]; seen {
			byPath[key] = -1
		} else {
			byPath[key] = i
		}
	}
	// n is a virtual parent for all roots.
	parent := make([]int, n)
	recent := make([]int64, n)
	for i, v := range nodes {
		parent[i], recent[i] = n, v.Modified
		if v.Parent == "" {
			continue
		}
		p, ok := byPath[filepath.Clean(v.Parent)]
		if ok && p >= 0 && p != i && (v.SourceID == "" || nodes[p].ID == v.SourceID) {
			parent[i] = p
		}
	}
	// Cut the first repeated edge in each chain, then mark that chain done.
	seen := make([]uint8, n)
	for i := range nodes {
		at := i
		for at != n && seen[at] == 0 {
			seen[at] = 1
			at = parent[at]
		}
		// Mark the entire cycle before cutting it. A branch discovered
		// later can still enter the cycle through any of its other nodes.
		cycle := at != n && seen[at] == 1
		for j := i; j != n && seen[j] == 1; j = parent[j] {
			seen[j] = 2
		}
		if cycle {
			parent[at] = n
		}
	}
	children := make([][]int, n+1)
	for i, p := range parent {
		children[p] = append(children[p], i)
	}
	// Reverse breadth-first order propagates activity from leaves to roots.
	order := slices.Clone(children[n])
	for i := 0; i < len(order); i++ {
		order = append(order, children[order[i]]...)
	}
	for _, i := range slices.Backward(order) {
		if p := parent[i]; p != n {
			recent[p] = max(recent[p], recent[i])
		}
	}
	for _, group := range children {
		slices.SortStableFunc(group, func(i, j int) int { return cmp.Compare(recent[j], recent[i]) })
	}
	out := make([]Row, 0, n)
	stack := []Row{{Index: n, Depth: -1}}
	for len(stack) > 0 {
		row := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if row.Index != n {
			out = append(out, row)
		}
		for _, i := range slices.Backward(children[row.Index]) {
			stack = append(stack, Row{i, row.Depth + 1})
		}
	}
	return out
}

// Prefix bounds the displayed indent even on deeply nested branches.
// Ported from pi-goui internal/core/session/threads.go.
func Prefix(depth int) string {
	if depth <= 0 {
		return ""
	}
	return strings.Repeat("  ", min(depth-1, 3)) + "↳ "
}
