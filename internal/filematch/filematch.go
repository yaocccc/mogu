// Package filematch ranks relative paths for "@file" completion. The daemon
// and clients rank the same way, so a client can narrow a complete earlier
// answer locally and get what the daemon would have returned.
package filematch

import (
	"slices"
	"strings"
	"unicode"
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
	q := lower(query)
	qr := []rune(q)
	var found []match
	for _, f := range files {
		if m, ok := score(f, q, qr); ok {
			found = append(found, m)
		}
	}
	slices.SortFunc(found, func(a, b match) int {
		if a.tier != b.tier {
			return a.tier - b.tier
		}
		if a.span != b.span {
			return a.span - b.span
		}
		if a.size != b.size {
			return a.size - b.size
		}
		return strings.Compare(a.path, b.path)
	})
	out := make([]string, len(found))
	for i, m := range found {
		out[i] = m.path
	}
	return out
}

func lower(s string) string { return strings.Map(unicode.ToLower, s) }

func score(f, q string, qr []rune) (match, bool) {
	p := strings.TrimSuffix(f, "/")
	lp := lower(p)
	name := lp[strings.LastIndexByte(lp, '/')+1:]
	m := match{path: f, span: len(qr) - 1, size: utf8.RuneCountInString(p)}
	ok := true
	switch {
	case name == q:
		m.tier = 0
	case strings.HasPrefix(name, q):
		m.tier = 1
	case strings.Contains(name, q):
		m.tier = 2
	default:
		if m.span, ok = subsequence(name, qr); ok {
			m.tier = 3
			break
		}
		m.span = len(qr) - 1
		switch {
		case strings.HasPrefix(lp, q):
			m.tier, ok = 4, true
		case strings.Contains(lp, q):
			m.tier, ok = 5, true
		default:
			m.span, ok = subsequence(lp, qr)
			m.tier = 6
		}
	}
	return m, ok
}

// subsequence reports whether q occurs in order in s, and the span of the
// greedy left-to-right match in runes.
func subsequence(s string, q []rune) (int, bool) {
	i, pos, first := 0, 0, 0
	for _, r := range s {
		if r == q[i] {
			if i == 0 {
				first = pos
			}
			if i++; i == len(q) {
				return pos - first, true
			}
		}
		pos++
	}
	return 0, false
}
