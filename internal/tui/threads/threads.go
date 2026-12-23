// Package threads orders session summaries without reading session files.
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
	Path, Parent           string
	Logical, ParentLogical bool
	ID, SourceID           string
	Modified               int64
}

// Row retains the input index so reordering never changes action targets.
type Row struct{ Index, Depth int }

func cleanKey(s string) string {
	if s == "" || s[0] == '.' {
		return filepath.Clean(s)
	}
	if strings.HasPrefix(s, "logical:") {
		if !strings.ContainsAny(s, "/\\") {
			return s
		}
	}
	if s[len(s)-1] == '/' || strings.Contains(s, "//") || strings.Contains(s, "/.") || strings.ContainsRune(s, '\\') {
		return filepath.Clean(s)
	}
	return s
}

// Order lists each parent before its descendants, sorting families and
// siblings by their most recent activity. Missing or ambiguous parents
// are roots. All traversals are iterative, including for corrupt histories.
func Order(nodes []Node) []Row {
	n := len(nodes)
	if n == 0 {
		return []Row{}
	}
	var byLogical, byFile map[string]int
	for i := range nodes {
		v := &nodes[i]
		if v.Path == "" {
			continue
		}
		if v.Logical {
			if byLogical == nil {
				byLogical = make(map[string]int, n)
			}
			if _, seen := byLogical[v.Path]; seen {
				byLogical[v.Path] = -1
			} else {
				byLogical[v.Path] = i
			}
		} else {
			if byFile == nil {
				byFile = make(map[string]int, n)
			}
			key := cleanKey(v.Path)
			if _, seen := byFile[key]; seen {
				byFile[key] = -1
			} else {
				byFile[key] = i
			}
		}
	}
	// n is a virtual parent for all roots.
	parent := make([]int, n)
	recent := make([]int64, n)
	deg := make([]int, n+1)
	for i := range nodes {
		v := &nodes[i]
		p := n
		recent[i] = v.Modified
		if v.Parent != "" {
			var idx int
			var ok bool
			if v.ParentLogical {
				idx, ok = byLogical[v.Parent]
			} else if byFile != nil {
				idx, ok = byFile[cleanKey(v.Parent)]
			}
			if ok && idx >= 0 && idx != i && (v.SourceID == "" || nodes[idx].ID == v.SourceID) {
				p = idx
			}
		}
		parent[i] = p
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
	for _, p := range parent {
		deg[p]++
	}
	pool := make([]int, n)
	children := make([][]int, n+1)
	off := 0
	for p, d := range deg {
		if d > 0 {
			children[p] = pool[off : off : off+d]
			off += d
		}
	}
	for i, p := range parent {
		children[p] = append(children[p], i)
	}
	// Reverse breadth-first order propagates activity from leaves to roots.
	order := make([]int, 0, n)
	order = append(order, children[n]...)
	for i := 0; i < len(order); i++ {
		order = append(order, children[order[i]]...)
	}
	for _, i := range slices.Backward(order) {
		if p := parent[i]; p != n {
			recent[p] = max(recent[p], recent[i])
		}
	}
	for _, group := range children {
		if len(group) > 1 {
			slices.SortStableFunc(group, func(i, j int) int { return cmp.Compare(recent[j], recent[i]) })
		}
	}
	out := make([]Row, 0, n)
	stack := make([]Row, 1, min(n+1, 64))
	stack[0] = Row{Index: n, Depth: -1}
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
func Prefix(depth int) string {
	if depth <= 0 {
		return ""
	}
	return strings.Repeat("  ", min(depth-1, 3)) + "↳ "
}
