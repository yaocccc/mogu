package render

import (
	"fmt"
	"iter"
	"net/url"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
)

// messageTarget is a half-open run of terminal cells on one transcript row.
// Targets are inert data; only the UI can resolve files or launch a program.
type messageTarget struct {
	row, start, end int
	target          string
	foldID          string
	foldOffset      int
	copyOnly        bool
	imagePath       string
}

// MessageAction distinguishes code buttons from openable destinations.
// Code is never passed to the link or file resolver.
type MessageAction struct {
	Text       string
	ImagePath  string // only assistant destinations eligible for daemon preview
	FoldID     string
	FoldOffset int // rows from the code header to this control
	CopyOnly   bool
	Start, End int // document cells of the target on its row
}

// MessageTargetAt returns the action under a document-relative terminal cell.
func (d Document) MessageTargetAt(row, cell int) (MessageAction, bool) {
	i := sort.Search(len(d.messageTargets), func(i int) bool {
		s := d.messageTargets[i]
		return s.row > row || (s.row == row && s.end > cell)
	})
	if i < len(d.messageTargets) {
		s := d.messageTargets[i]
		if s.row == row && s.start <= cell {
			return MessageAction{
				Text: s.target, ImagePath: s.imagePath, FoldID: s.foldID, FoldOffset: s.foldOffset,
				CopyOnly: s.copyOnly, Start: s.start, End: s.end,
			}, true
		}
	}
	return MessageAction{}, false
}

func appendMessageTargets(dst, src []messageTarget, row, cell int) []messageTarget {
	start := len(dst)
	dst = append(dst, src...)
	offsetMessageTargets(dst[start:], row, cell)
	return dst
}

func offsetMessageTargets(targets []messageTarget, row, cell int) {
	for i := range targets {
		targets[i].row += row
		targets[i].start += cell
		targets[i].end += cell
	}
}

func copyButton(theme config.Theme) string { return tr(theme, "Copy", "复制") }

// HoverCopy repaints the dim code copy button at cells [start, end) of a
// rendered row in the normal text color, keeping the block background.
func HoverCopy(line string, start, end int, theme config.Theme) string {
	button := copyButton(theme)
	if ansi.Strip(ansi.Cut(line, start, end)) != button {
		return line
	}
	return strings.Replace(line, paint(button, theme.Muted), paint(button, theme.Text), 1)
}

func (l codeLabel) footerText(theme config.Theme) string {
	if l.hidden == 0 {
		return "⌃ " + tr(theme, "Collapse", "收起")
	}
	en := Variant(l.hidden == 1, "⌄ Show %d more line", "⌄ Show %d more lines")
	return fmt.Sprintf(tr(theme, en, "⌄ 展开剩余 %d 行"), l.hidden)
}

// Center the action at the cutoff. The full row, including its rules, is clickable.
func (l codeLabel) footer(width int, theme config.Theme) string {
	label := l.footerText(theme)
	if ansi.StringWidth(label) > width {
		label = Variant(l.hidden == 0, "-", fmt.Sprintf("+%d", l.hidden))
		if len(label) > width {
			label = "+"
		}
	}
	space := width - ansi.StringWidth(label)
	action := paint(label, theme.Accent)
	if space < 4 {
		return strings.Repeat(" ", space/2) + action
	}
	left, right := space/2-1, (space+1)/2-1
	dim := visualDim(theme)
	return paint(strings.Repeat("─", left), dim) + " " + action + " " + paint(strings.Repeat("─", right), dim)
}

// Include a gap before the buttons and one cell of background after the content.
func (l codeLabel) snugWidth(rows []string, theme config.Theme) int {
	w := ansi.StringWidth(rows[0]) + 1 + ansi.StringWidth(copyButton(theme))
	if l.foldID != "" {
		if l.hidden == 0 {
			w += ansi.StringWidth(tr(theme, "Collapse", "收起")) + 1
		}
		w = max(w, ansi.StringWidth(l.footerText(theme))+5)
	}
	for _, row := range rows[1:] {
		w = max(w, ansi.StringWidth(row))
	}
	return w + 1
}

// decorateCode runs on section-owned rows after measuring the bubble. Its
// padding must not widen compact messages or be trimmed as prose whitespace.
// A snug block is only as wide as its longest row and its header.
func (d *Document) decorateCode(rows []string, labels []codeLabel, top, left, width int, bg string, snug bool, theme config.Theme) {
	if len(labels) == 0 {
		return
	}
	button := copyButton(theme)
	bw := ansi.StringWidth(button)
	for _, label := range labels {
		// User and summary bubbles have no separate code surface. Keep their
		// short blocks unchanged; add buttons only when there is a fold.
		if bg == "" && label.foldID == "" {
			continue
		}
		y := label.row - top
		w, pad := width, 0
		if snug {
			w = min(width, label.snugWidth(rows[y:label.end-top], theme))
			pad = 1
		}
		if x := w - pad - bw; label.code != "" && x >= 0 {
			buttons := paint(button, theme.Muted)
			d.messageTargets = append(d.messageTargets, messageTarget{
				row: label.row, start: left + x, end: left + x + bw, target: label.code, copyOnly: true,
			})
			if label.foldID != "" && label.hidden == 0 && x > 0 {
				toggle := tr(theme, "Collapse", "收起")
				if ansi.StringWidth(toggle)+1 > x {
					toggle = "-"
				}
				tw := ansi.StringWidth(toggle)
				gap := min(1, x-tw)
				x -= tw + gap
				buttons = paint(toggle, theme.Accent) + strings.Repeat(" ", gap) + buttons
				d.messageTargets = append(d.messageTargets, messageTarget{
					row: label.row, start: left + x, end: left + x + tw, foldID: label.foldID,
				})
			}
			title := fit(rows[y], max(0, x-1))
			rows[y] = title + strings.Repeat(" ", x-ansi.StringWidth(title)) + buttons
		}
		if label.foldID != "" {
			footer := label.end - 1
			rows[footer-top] = label.footer(w, theme)
			d.messageTargets = append(d.messageTargets, messageTarget{
				row: footer, start: left, end: left + w, foldID: label.foldID, foldOffset: footer - label.row,
			})
		}
		if bg != "" {
			for i := y; i < label.end-top; i++ {
				rows[i] = backgroundRow(rows[i], w, bg)
			}
		}
	}
	sort.Slice(d.messageTargets, func(i, j int) bool {
		a, b := d.messageTargets[i], d.messageTargets[j]
		return a.row < b.row || a.row == b.row && a.start < b.start
	})
}

func messageTokens(source string, assistant bool, joins map[string]rune) iter.Seq[string] {
	if !assistant || !strings.Contains(source, "`") {
		return strings.FieldsFuncSeq(source, tokenSeparator)
	}
	return func(yield func(string) bool) {
		code := false
		for part := range strings.SplitSeq(source, "`") {
			if code && previewPath(part) != "" {
				for i, r := range part {
					if tokenSeparator(r) {
						joins[part[:i]] = r
					}
				}
				if !yield(part) {
					return
				}
			} else {
				for token := range strings.FieldsFuncSeq(part, tokenSeparator) {
					if !yield(token) {
						return
					}
				}
			}
			code = !code
		}
	}
}

func tokenSeparator(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune("`\"'<>[](){}*,;|，。！？；：（）【】《》「」、“”‘’", r)
}

func plainTarget(token string) string {
	token = strings.TrimRight(token, ".:!?")
	if strings.Contains(token, "://") {
		if u, err := url.Parse(token); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" {
			return token
		}
		return ""
	}
	if len(token) > 1 && (strings.ContainsAny(token, "/.\\") || token == "Makefile" || token == "Dockerfile" || token == "LICENSE" || token == "README") {
		return token
	}
	return ""
}

func markdownDestination(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || raw == "" {
		return ""
	}
	if u.Scheme == "http" || u.Scheme == "https" {
		if u.Hostname() != "" {
			return raw
		}
	} else if u.Scheme == "" && u.Host == "" && u.Path != "" && strings.IndexFunc(u.Path, unicode.IsControl) < 0 {
		return u.Path
	}
	return ""
}

// Inspect renderer-generated OSC 8 before framing and consume it (don't let
// the terminal open arbitrary schemes). For ordinary paths, require an exact
// source token to avoid manufacturing destinations by joining unrelated lines.
func messageRows(source string, rows []string, labels []codeLabel, assistant bool) ([]string, []messageTarget) {
	candidates := map[string][]int{}
	lengths := map[int]bool{}
	count := 0
	// In assistant inline code the entire path can contain spaces or
	// parentheses. Keep these separators only inside exact source paths.
	joins := map[string]rune{}
	for token := range messageTokens(Clean(source), assistant, joins) {
		if s := plainTarget(token); s != "" {
			candidates[s] = append(candidates[s], count)
			lengths[len(s)] = true
			count++
		}
	}
	var targets, parts []messageTarget
	var word strings.Builder
	var ends []int // byte offsets at visual row boundaries, not cell counts
	// Identical rows can be two source tokens or one wrapped path. Match
	// occurrences in source order, skipping tokens hidden by Markdown.
	next := 0
	match := func(raw string, first, start int) int {
		last, best := first, count
		consider := func(i int) {
			positions := candidates[raw[start:ends[i]]]
			if j := sort.SearchInts(positions, next); j < len(positions) && positions[j] < best {
				last, best = i+1, positions[j]
			}
		}
		if first+1 == len(ends) {
			consider(first)
		} else {
			// Probe source lengths rather than rehashing every wrapped prefix.
			for n := range lengths {
				end := start + n
				if end < ends[first] || end > len(raw) {
					continue
				}
				if i := sort.SearchInts(ends, end); ends[i] == end {
					consider(i)
				}
			}
		}
		if last != first {
			next = best + 1
		}
		return last
	}
	codeEnd := 0
	flush := func() {
		raw := strings.TrimRight(word.String(), ".:!?")
		// Only ASCII punctuation was trimmed. It may occupy a separate row.
		for i := len(parts) - 1; i >= 0 && ends[i] > len(raw); i-- {
			parts[i].end -= ends[i] - len(raw)
			if parts[i].end > parts[i].start {
				ends[i] = len(raw)
				break
			}
			parts, ends = parts[:i], ends[:i]
		}
		for first, start := 0, 0; first < len(parts); {
			last := match(raw, first, start)
			if last == first {
				// A non-target line can precede a target without a blank row.
				first, start = first+1, ends[first]
				continue
			}
			spans := parts[first:last]
			token := raw[start:ends[last-1]]
			if assistant && spans[0].row >= codeEnd {
				spans = markImagePath(spans, token)
			}
			for _, p := range spans {
				p.target = token
				targets = append(targets, p)
			}
			first, start = last, ends[last-1]
		}
		parts, ends = parts[:0], ends[:0]
		word.Reset()
	}
	var cleaned []string
	var link, imagePath string
	var inLink bool
	for y, row := range rows {
		if len(labels) > 0 && labels[0].row == y {
			// A language tag may itself resemble a path. Headers are UI only.
			flush()
			codeEnd = labels[0].end
			labels = labels[1:]
			continue
		}
		hasOSC := strings.Contains(row, "\x1b]8;")
		if !hasOSC && !inLink && len(candidates) == 0 {
			continue
		}
		var out strings.Builder
		x := 0
		if y < codeEnd && strings.HasPrefix(row, " ") {
			// Count the inset without splitting a path across wrapped rows.
			x, row = 1, row[1:]
		}
		// A wide character can wrap with one padding cell left on the
		// preceding row. Delay splitting at a space until we know it
		// isn't trailing padding. match still requires an exact source token.
		space, inline, lastInline := false, false, false
		for s, cells := range sequences(row) {
			if params, ok := strings.CutPrefix(s, "\x1b]8;"); ok {
				flush()
				_, raw, _ := strings.Cut(params, ";")
				raw = strings.TrimSuffix(strings.TrimSuffix(raw, "\a"), "\x1b\\")
				inLink, link = raw != "", markdownDestination(raw)
				if assistant {
					imagePath = previewPath(link)
				}
				continue
			}
			if hasOSC {
				out.WriteString(s)
			}
			if cells == 0 {
				// Inline code can touch adjacent prose without whitespace.
				// Only inline code has a background before framing.
				inline = assistant && y >= codeEnd && (strings.Contains(s, ";48;2;") || strings.HasPrefix(s, "\x1b[48;"))
				continue
			}
			if inLink {
				if link != "" {
					i := len(targets) - 1
					if i >= 0 && targets[i].target == link && targets[i].row == y && targets[i].end == x {
						targets[i].end += cells
					} else {
						targets = append(targets, messageTarget{row: y, start: x, end: x + cells, target: link, imagePath: imagePath})
					}
				}
			} else if len(candidates) > 0 {
				r, _ := utf8.DecodeRuneInString(s)
				if space || x > 0 && inline != lastInline && !tokenSeparator(r) {
					flush()
				}
				split := tokenSeparator(r) && (!inline || joins[word.String()] != r)
				space = split && r == ' '
				if split {
					if !space {
						flush()
					}
				} else {
					word.WriteString(s)
					i := len(parts) - 1
					if i >= 0 && parts[i].row == y {
						parts[i].end += cells
						ends[i] = word.Len()
					} else {
						parts = append(parts, messageTarget{row: y, start: x, end: x + cells})
						ends = append(ends, word.Len())
					}
				}
			}
			lastInline = inline
			x += cells
		}
		if hasOSC {
			if cleaned == nil {
				cleaned = append([]string(nil), rows...)
			}
			cleaned[y] = out.String()
		}
		if x == 0 {
			flush()
		}
	}
	flush()
	if cleaned != nil {
		rows = cleaned
	}
	return rows, targets
}
