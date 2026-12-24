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
		base := strings.LastIndexByte(path, '/') + 1
		var tier, span, size int
		if isASCII(path) {
			if !qASCII {
				continue
			}
			tier, span = scoreASCII(path[base:], q)
			if span < 0 && base != 0 {
				// Path-only matches cannot beat a pruned prefix of basename matches.
				if pruned && found[limit-1].tier <= 3 {
					continue
				}
				// Since basename already missed, any path match must start in path[:base].
				first := indexFoldASCII(path[:base], q[0])
				if first < 0 {
					continue
				}
				tier, span = scoreASCIIFrom(path, q, first)
				tier = max(1, tier) + 3
			}
			if span < 0 {
				continue
			}
			size = len(path)
		} else {
			tier, span = score(strings.ToLower(path[base:]), q, width)
			if span < 0 && base != 0 {
				// Path-only matches cannot beat a pruned prefix of basename matches.
				if pruned && found[limit-1].tier <= 3 {
					continue
				}
				tier, span = score(strings.ToLower(path), q, width)
				tier = max(1, tier) + 3
			}
			if span < 0 {
				continue
			}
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
	i := 0
	for ; i+8 <= len(s); i += 8 {
		if (s[i+7]|s[i+6]|s[i+5]|s[i+4]|s[i+3]|s[i+2]|s[i+1]|s[i])&0x80 != 0 {
			return false
		}
	}
	var b byte
	for ; i < len(s); i++ {
		b |= s[i]
	}
	return b&0x80 == 0
}

// indexFoldASCII returns the first index in pure-ASCII s matching lowercase
// ASCII byte lower, or -1 if absent.
func indexFoldASCII(s string, lower byte) int {
	if lower < 'a' || lower > 'z' {
		return strings.IndexByte(s, lower)
	}
	if len(s) >= 24 {
		i := strings.IndexByte(s, lower)
		upper := lower - ('a' - 'A')
		if i < 0 {
			return strings.IndexByte(s, upper)
		}
		if j := strings.IndexByte(s[:i], upper); j >= 0 {
			return j
		}
		return i
	}
	for i := 0; i < len(s); i++ {
		if s[i]|0x20 == lower {
			return i
		}
	}
	return -1
}

func hasPrefixFoldASCII(s, q string) bool {
	for i := 0; i < len(q); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != q[i] {
			return false
		}
	}
	return true
}

func indexSubstrFoldASCII(s, q string) int {
	q0, qn := q[0], len(q)
	for off := 0; off <= len(s)-qn; {
		idx := indexFoldASCII(s[off:len(s)-qn+1], q0)
		if idx < 0 {
			return -1
		}
		pos := off + idx
		if hasPrefixFoldASCII(s[pos+1:], q[1:]) {
			return pos
		}
		off = pos + 1
	}
	return -1
}

// scoreASCII scores a pure-ASCII candidate against a nonempty lowercase
// pure-ASCII query without allocating. Byte indices equal rune indices.
func scoreASCII(s, q string) (tier, span int) {
	if len(s) < len(q) {
		return 3, -1
	}
	first := indexFoldASCII(s, q[0])
	if first < 0 {
		return 3, -1
	}
	return scoreASCIIFrom(s, q, first)
}

func scoreASCIIFrom(s, q string, first int) (tier, span int) {
	qn := len(q)
	if len(s)-first < qn {
		return 3, -1
	}
	pos := first
	for k := 1; k < qn; k++ {
		c := q[k]
		pos++
		if c >= 'a' && c <= 'z' {
			for pos < len(s) && s[pos]|0x20 != c {
				pos++
			}
		} else {
			for pos < len(s) && s[pos] != c {
				pos++
			}
		}
		if pos >= len(s) {
			return 3, -1
		}
	}
	if span = pos - first; span == qn-1 {
		if first == 0 {
			if len(s) == qn {
				return 0, span
			}
			return 1, span
		}
		return 2, span
	}
	if indexSubstrFoldASCII(s[first+1:], q) >= 0 {
		return 2, qn - 1
	}
	return 3, span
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
