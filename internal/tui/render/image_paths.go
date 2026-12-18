package render

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// Match web/src/lib/fileLinks.ts, restricted to our raster decoders.
// Markdown destinations have already been unescaped by markdownDestination.
// Never clean a path: the daemon alone resolves it against the session cwd.
var (
	imagePathPattern = regexp.MustCompile(`(?i)^[\pL\pM\pN._+() &/-]+\.(png|jpe?g|gif|webp)$`)
	domainPath       = regexp.MustCompile(`(?i)^(www\.|[^/]+\.[a-z]{2,}/)`)
	prosePrefix      = regexp.MustCompile(`(?i)^(请?(?:打开|查看)(?:\.?/|[a-z0-9])|\p{Han}*在/)`)
	proseSuffix      = regexp.MustCompile(`\p{Han}+$`)
)

func previewPath(raw string) string {
	if !imagePathPattern.MatchString(raw) {
		return ""
	}
	path := strings.TrimPrefix(raw, "./")
	if domainPath.MatchString(path) || strings.Contains(raw, "//") {
		return ""
	}
	for part := range strings.SplitSeq(strings.TrimPrefix(path, "/"), "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.TrimSpace(part) != part {
			return ""
		}
	}
	return path
}

// A bare path may touch Chinese prose. Trim only the recognized cues and
// keep the resulting cell range correct even if the phrase wraps.
func markImagePath(spans []messageTarget, token string) []messageTarget {
	prefix := strings.TrimRightFunc(prosePrefix.FindString(token), func(r rune) bool { return !unicode.Is(unicode.Han, r) })
	suffix := proseSuffix.FindString(token)
	raw := strings.TrimSuffix(strings.TrimPrefix(token, prefix), suffix)
	path := previewPath(raw)
	if path == "" {
		return spans
	}
	// Intersect the visible path with each run of the wrapped token.
	left := ansi.StringWidth(prefix)
	right := left + ansi.StringWidth(raw)
	out := spans[:0]
	pos := 0
	for _, p := range spans {
		end := pos + p.end - p.start
		p.start += max(0, left-pos)
		p.end -= max(0, end-right)
		if p.start < p.end {
			p.imagePath = path
			out = append(out, p)
		}
		pos = end
	}
	return out
}
