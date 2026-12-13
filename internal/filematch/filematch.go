// Package filematch ranks relative paths for "@file" completion. The daemon
// and clients rank the same way, so a client can narrow a complete earlier
// answer locally and get what the daemon would have returned.
package filematch

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"
)

type match struct {
	path             string
	tier, span, size int
}

// Rank returns the files matching query, best first. Paths are relative and
// directories end with "/", which is ignored for matching but kept in the
// result. An empty query keeps the input order. Matching is case-insensitive
// and in order but not necessarily contiguous ("gitn" finds ".gitignore").
//
// Tiers: the base name equal to, starting with, containing, or holding the
// query as a subsequence; then the whole path starting with, containing, or
// holding it. Within a tier a smaller span (last minus first matched rune
// position, greedy from the first occurrence of the first rune) wins, then a
// shorter path in runes, then the original path in byte (code point) order.
func Rank(files []string, query string) []string {
	if query == "" {
		return slices.Clone(files)
	}
	q := strings.ToLower(query)
	qr := []rune(q)
	found := make([]match, 0, len(files))
	for _, f := range files {
		path := strings.TrimSuffix(f, "/")
		lower := strings.ToLower(path)
		name := lower[strings.LastIndexByte(lower, '/')+1:]
		tier, span := score(name, q, qr)
		if span < 0 && len(name) != len(lower) {
			tier, span = score(lower, q, qr)
			tier = max(1, tier) + 3
		}
		if span >= 0 {
			found = append(found, match{f, tier, span, utf8.RuneCountInString(path)})
		}
	}
	slices.SortFunc(found, func(a, b match) int {
		if d := cmp.Or(a.tier-b.tier, a.span-b.span, a.size-b.size); d != 0 {
			return d
		}
		return strings.Compare(a.path, b.path)
	})
	out := make([]string, len(found))
	for i, m := range found {
		out[i] = m.path
	}
	return out
}

// score is shared by the base name (tiers 0–3) and path (tiers 4–6).
// An exact path also starts with the query, but must sort after a name match.
func score(s, query string, q []rune) (tier, span int) {
	switch index := strings.Index(s, query); {
	case index == 0 && len(s) == len(query):
		return 0, len(q) - 1
	case index == 0:
		return 1, len(q) - 1
	case index > 0:
		return 2, len(q) - 1
	}
	i, first, pos := 0, 0, 0
	for _, r := range s {
		if r == q[i] {
			if i == 0 {
				first = pos
			}
			if i++; i == len(q) {
				return 3, pos - first
			}
		}
		pos++
	}
	return 3, -1
}
