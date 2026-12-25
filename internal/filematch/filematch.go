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
	return Top(files, query, len(files))
}

// Top returns the same prefix as Rank without retaining every match for a
// short completion menu. Prune only after collecting at least two menus.
func Top(files []string, query string, limit int) []string {
	limit = min(max(limit, 0), len(files))
	if query == "" {
		return slices.Clone(files[:limit])
	}
	if limit == 0 {
		return []string{}
	}
	q := strings.ToLower(query)
	qASCII := isASCII(q)
	width := len(q)
	if !qASCII {
		width = utf8.RuneCountInString(q)
	}
	// A small scratch buffer avoids a heap allocation for narrow searches.
	var small [32]match
	found := small[:0]
	pruned := false
	for i, f := range files {
		path := strings.TrimSuffix(f, "/")
		ascii := isASCII(path)
		if ascii && !qASCII {
			continue
		}
		base := strings.LastIndexByte(path, '/') + 1
		tier, span := 3, -1
		if !ascii || mayMatchASCII(path[base:], q) {
			tier, span = score(strings.ToLower(path[base:]), q, width)
		}
		if span < 0 && base != 0 {
			// Path-only matches cannot beat a pruned prefix of basename matches.
			if pruned && found[limit-1].tier <= 3 {
				continue
			}
			if !ascii || mayMatchASCII(path, q) {
				tier, span = score(strings.ToLower(path), q, width)
				tier = max(1, tier) + 3
			}
		}
		if span < 0 {
			continue
		}
		size := len(path)
		if !ascii {
			size = utf8.RuneCountInString(path)
		}
		if len(found) == cap(found) {
			if len(found) >= 2*limit {
				slices.SortFunc(found, compare)
				found = found[:limit]
				pruned = true
			} else {
				room := min(len(files)-i, 2*limit-len(found))
				if i >= 2*len(found) {
					room = min(room, max(1024, len(found)))
				}
				found = slices.Grow(found, room)
			}
		}
		// After pruning, the sorted prefix already contains limit matches.
		// Appending better candidates can only lower the cutoff.
		m := match{f, tier, span, size}
		if !pruned || compare(m, found[limit-1]) < 0 {
			found = append(found, m)
		}
	}
	slices.SortFunc(found, compare)
	found = found[:min(limit, len(found))]
	out := make([]string, len(found))
	for i, m := range found {
		out[i] = m.path
	}
	return out
}

func compare(a, b match) int {
	if d := cmp.Or(a.tier-b.tier, a.span-b.span, a.size-b.size); d != 0 {
		return d
	}
	return strings.Compare(a.path, b.path)
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func lowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// mayMatchASCII reports whether pure-ASCII s contains lowercase pure-ASCII q
// as a case-insensitive subsequence.
func mayMatchASCII(s, q string) bool {
	if len(s) < len(q) {
		return false
	}
	for i, k := 0, 0; k < len(q); k++ {
		for i < len(s) && lowerASCII(s[i]) != q[k] {
			i++
		}
		if i >= len(s) {
			return false
		}
		i++
	}
	return true
}

// score is shared by the base name (tiers 0–3) and path (tiers 4–6).
// An exact path also starts with the query, but must sort after a name match.
func score(s, query string, width int) (tier, span int) {
	switch index := strings.Index(s, query); {
	case index == 0 && len(s) == len(query):
		return 0, width - 1
	case index == 0:
		return 1, width - 1
	case index > 0:
		return 2, width - 1
	}
	first, pos, end := 0, 0, 0
	for i, r := range query {
		index := strings.IndexRune(s[end:], r)
		if index < 0 {
			return 3, -1
		}
		pos = end + index
		if i == 0 {
			first = pos
		}
		// Use the matched text's width: RuneError can consume one invalid
		// byte or a full rune.
		_, n := utf8.DecodeRuneInString(s[pos:])
		end = pos + n
	}
	return 3, utf8.RuneCountInString(s[first:pos])
}
