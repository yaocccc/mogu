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

// Top returns the same prefix as Rank.
func Top(files []string, query string, limit int) []string {
	limit = min(max(limit, 0), len(files))
	if query == "" {
		return slices.Clone(files[:limit])
	}
	if limit == 0 {
		return []string{}
	}
	q := strings.ToLower(query)
	width := utf8.RuneCountInString(q)
	var found []match
	for _, f := range files {
		path := strings.TrimSuffix(f, "/")
		base := strings.LastIndexByte(path, '/') + 1
		tier, span := score(strings.ToLower(path[base:]), q, width)
		if span < 0 && base != 0 {
			tier, span = score(strings.ToLower(path), q, width)
			tier = max(1, tier) + 3
		}
		if span >= 0 {
			found = append(found, match{f, tier, span, utf8.RuneCountInString(path)})
			// Keep one page in four so most of each sort is new matches.
			// At least limit paths already rank as well as any discarded one.
			if len(found) == 4*limit {
				slices.SortFunc(found, compare)
				found = found[:limit]
			}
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
