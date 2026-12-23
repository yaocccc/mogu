package render

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

func styledTheme(style string) config.Theme {
	theme := testTheme()
	theme.MessageStyle = style
	return theme
}

// areaRows strips ANSI and the side margins, leaving the message area.
func areaRows(doc Document, width int, theme config.Theme) []string {
	left, right, _ := MessageColumns(width, theme)
	rows := strings.Split(ansi.Strip(doc.FullText()), "\n")
	for i, row := range rows {
		rows[i] = ansi.Cut(row, left, right)
		// A style3 assistant surface starts with its marker; strip it too so
		// rows compare by their layout inside the surface.
		if assistantMarker(right-left, theme) {
			rows[i] = strings.TrimPrefix(rows[i], "▎ ")
		}
	}
	return rows
}

func styleItems() []view.Item {
	return []view.Item{
		{ID: "u", Role: "user", Text: "检查 Worker 调度逻辑"},
		{ID: "a", Role: "assistant", Text: "Start"},
		{ID: "t1", Role: "tool", ToolName: "bash", Arguments: json.RawMessage(`{"command":"ls /tmp"}`), Text: "a\nb", HasResult: true},
		{ID: "t2", Role: "tool", ToolName: "read", Arguments: json.RawMessage(`{"path":"x.go"}`), Text: "package x\n\tfunc f() {}", HasResult: true},
		{ID: "b", Role: "assistant", Text: "检查完成\n\n```go\nfunc f() {\n\tif x {\n\t\treturn\n\t}\n}\n```"},
	}
}

const boxRunes = "╭╮╰╯─┌┐└┘├┤" // │ alone is the code view's line-number gutter.

// stripResultGuides replaces style3's dim tool-result guide ("│ " / "└ "
// after the two-cell tool indent) with the spaces it stands in for, so
// layout checks shared with style2 still apply. It reports guide rows.
func stripResultGuides(rows []string, theme config.Theme) []bool {
	guides := make([]bool, len(rows))
	if !toolGutter(theme) {
		return guides
	}
	for i, row := range rows {
		for _, g := range []string{"  │ ", "  └ "} {
			if strings.HasPrefix(row, g) {
				rows[i], guides[i] = "    "+row[len(g):], true
			}
		}
	}
	return guides
}

func TestMinimalStylesDrawNoLines(t *testing.T) {
	opts := Options{Width: 70, AssistantTitle: "Claude", AssistantStats: map[string]string{"b": "29.4s"}, Expanded: map[string]bool{"tool-group:t1": true, "t2": true}}
	for _, style := range []string{config.MessageStyle2, config.MessageStyle3} {
		theme := styledTheme(style)
		doc := Transcript(styleItems(), theme, opts)
		checkWidth(t, doc.FullText(), opts.Width)
		area := areaRows(doc, opts.Width, theme)
		guides := stripResultGuides(area, theme)
		if style == config.MessageStyle3 {
			// read x.go: one guide per displayed result row, ending in └.
			n, last := 0, -1
			for i, g := range guides {
				if g {
					n, last = n+1, i
				}
			}
			require.Thatf(t, n == 4 && strings.Contains(ansi.Strip(doc.FullText()), "  └ 2 │     func f() {}") && strings.Contains(area[last], "func f()"), "style3 result guide %d rows:\n%s", n, ansi.Strip(doc.FullText()))
		}
		plain := strings.Join(area, "\n")
		require.Thatf(t, !strings.ContainsAny(plain, boxRunes) && !strings.Contains(plain, "\n│"), "%s drew lines:\n%s", style, plain)
		mustHave(t, plain, "◈ Claude", "29.4s", "You", "2 calls", "read", "package x")
		// One presentation cell precedes the two four-column tabs.
		require.Thatf(t, strings.Contains(plain, "\n         return"), "%s lost code indentation:\n%s", style, plain)
		rows := strings.Split(plain, "\n")
		for _, row := range rows {
			require.Thatf(t, !strings.Contains(row, "检查完成") || strings.HasPrefix(row, "检查完成"), "%s indents prose: %q", style, row)
			require.Thatf(t, !strings.Contains(row, "bash") || !strings.Contains(row, "ls /tmp") || strings.HasPrefix(row, "  › ✓ bash"), "%s tool call indent: %q", style, row)
			require.Thatf(t, !strings.Contains(row, "│ package x") || strings.HasPrefix(row, "    1 │ package x"), "%s tool result indent: %q", style, row)
		}
		wantBg := messageBackground("user", theme)
		if style == config.MessageStyle3 {
			wantBg = cardBackground(theme)
		}
		require.Thatf(t, wantBg != "" && strings.Contains(doc.FullText(), wantBg), "%s missing user background", style)
		// Blocks still map onto their rows.
		for _, b := range doc.Blocks {
			require.Thatf(t, b.Start >= 0 && b.End <= len(rows) && b.Start < b.End, "%s block %+v outside %d rows", style, b, len(rows))
			switch b.ID {
			case "b":
				require.Thatf(t, strings.Contains(strings.Join(rows[b.Start:b.End], "\n"), "检查完成"), "%s block b=%q", style, rows[b.Start:b.End])
			case "tool-group:t1":
				require.Thatf(t, strings.Contains(rows[b.Start], "2 calls"), "%s group row %q", style, rows[b.Start])
			}
		}
		require.Thatf(t, doc.DocumentRows.LineCount() == len(rows), "%s line count %d rows %d", style, doc.DocumentRows.LineCount(), len(rows))
		for y := range rows {
			_, ok := doc.DocumentRows.Span(y)
			require.Thatf(t, ok, "%s row %d has no content span", style, y)
		}
	}
}

func TestMinimalUserRightAlignedAndAssistantWidthStable(t *testing.T) {
	theme := styledTheme(config.MessageStyle2)
	doc := Transcript([]view.Item{{ID: "u", Role: "user", Text: "hi"}}, theme, Options{Width: 60})
	rows := strings.Split(doc.FullText(), "\n")
	n := ansi.StringWidth(rows[0])
	require.Thatf(t, n == 58 && strings.HasPrefix(ansi.Strip(rows[0]), "  "), "user row not right-aligned to the 58-cell area: %d %q", n, rows[0])
	bg := messageBackground("user", theme)
	require.Thatf(t, bg != "" && strings.Contains(rows[0], bg), "user background missing: %q", rows[0])
	heading := func(text string) string {
		d := Transcript([]view.Item{{ID: "a", Role: "assistant", Text: text}}, theme, Options{Width: 60, AssistantTitle: "M", AssistantStats: map[string]string{"a": "1s"}})
		return ansi.Strip(strings.Split(d.FullText(), "\n")[0])
	}
	short, long := heading("a"), heading(strings.Repeat("word ", 30))
	require.Thatf(t, short == long && short == "  ◈ M", "expected a stable title-only heading: %q vs %q", short, long)
}

// style2 user bubbles: one padding cell each side, no blank closing row,
// and the gap to the next message stays unpainted.
func TestStyle2UserBubbleSnug(t *testing.T) {
	theme := styledTheme(config.MessageStyle2)
	bg := messageBackground("user", theme)
	width := 60
	for _, text := range []string{"你好 [image1]", "第一段 [image1]\n\n第二段 https://example.com/x"} {
		items := []view.Item{{ID: "u", Role: "user", Text: text, Images: []view.Image{{MimeType: "image/png"}}}, {ID: "a", Role: "assistant", Text: "ok"}}
		doc := Transcript(items, theme, Options{Width: width, AssistantTitle: "M"})
		user := blockByID(t, doc, "u")
		rows := doc.Range(0, doc.LineCount())
		var painted []string
		for _, row := range rows[user.Start:user.End] {
			if strings.Contains(row, bg) {
				painted = append(painted, row)
			}
		}
		require.Thatf(t, len(painted) >= 2, "%q: bubble rows %q", text, rows)
		// The last painted row carries text: no blank closing row.
		if last := strings.TrimSpace(ansi.Strip(painted[len(painted)-1])); last == "" {
			t.Fatalf("%q: blank closing row %q", text, painted)
		}
		// Exactly one cell of padding left and right of the widest row/title.
		// Unpainted alignment spaces precede the background SGR.
		bubble := ansi.StringWidth(painted[0]) - leading(painted[0])
		widest := 0
		for _, row := range painted {
			plain := ansi.Strip(row)
			start := ansi.StringWidth(plain) - bubble
			inner := ansi.Cut(plain, start, start+bubble)
			if strings.TrimSpace(inner) == "" {
				continue // a blank line inside the message
			}
			require.Thatf(t, inner[0] == ' ' && inner[1] != ' ', "%q: left padding not one cell: %q", text, inner)
			widest = max(widest, ansi.StringWidth(strings.TrimRight(inner, " ")))
		}
		require.Thatf(t, widest+1 == bubble, "%q: right padding: bubble %d widest %d", text, bubble, widest)
		// Inner blank lines keep the background; the gap after does not.
		if strings.Contains(text, "\n\n") {
			found := false
			for _, row := range painted {
				found = found || strings.TrimSpace(ansi.Strip(row)) == ""
			}
			require.Thatf(t, found, "inner blank line lost its background: %q", painted)
		}
		gap := rows[user.End]
		require.Thatf(t, gap == "", "%q: message gap painted: %q", text, gap)
		// Selection spans start at the text, after the single padding cell.
		for y := user.Start; y < user.End; y++ {
			span, _ := doc.Span(y)
			require.Thatf(t, !span.Content || span.End <= span.Start || ansi.Cut(ansi.Strip(rows[y]), span.Start-1, span.Start) == " ", "%q: span %+v misaligned on %q", text, span, ansi.Strip(rows[y]))
		}
		// Link targets and the image link point at their text.
		for y, row := range rows {
			if at := strings.Index(ansi.Strip(row), "https://example.com/x"); at >= 0 {
				cell := ansi.StringWidth(ansi.Strip(row)[:at])
				got, ok := doc.MessageTargetAt(y, cell+1)
				require.Thatf(t, ok && strings.Contains(got.Text, "example.com"), "link target at %d,%d: %q %v", y, cell, got.Text, ok)
			}
		}
		require.Thatf(t, len(doc.ImageLinks) == 1 && strings.Contains(ansi.Cut(rows[doc.ImageLinks[0].Row], doc.ImageLinks[0].Start, doc.ImageLinks[0].End), "image1"), "%q: image links %+v", text, doc.ImageLinks)
		var cache TranscriptCache
		require.Thatf(t, cache.Transcript(items, theme, Options{Width: width, AssistantTitle: "M"}).FullText() == doc.FullText(), "%q: cached layout differs", text)
		checkWidth(t, doc.FullText(), width)
	}
}

// style2 queued bubbles share the snug layout and use the freed closing row.
func TestStyle2QueuedSnug(t *testing.T) {
	theme := styledTheme(config.MessageStyle2)
	rows := QueuedInputs([]QueueEntry{{Text: "one"}, {Text: "two"}, {Text: "three"}, {Text: "four"}}, "alt+up · edit first", 60, 6, theme)
	require.Thatf(t, len(rows) == 6, "rows %d, want 6: %q", len(rows), rows)
	last := ansi.Strip(rows[len(rows)-1])
	require.Thatf(t, strings.Contains(last, "alt+up") && strings.HasSuffix(last, " ") && !strings.HasSuffix(last, "  "), "hint row is not the last, single-padded row: %q", last)
	checkWidth(t, strings.Join(rows, "\n"), 60)
}

func TestMessageStyleCacheAndColdLayout(t *testing.T) {
	items := styleItems()
	for range 20 { // Enough history to exercise the parallel cold path.
		items = append(items, view.Item{ID: "x" + string(rune('a'+len(items))), Role: "assistant", Text: "**more** text"})
	}
	var cache TranscriptCache
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2, config.MessageStyle3, config.MessageStyle1} {
		theme := styledTheme(style)
		opts := Options{Width: 72, Expanded: map[string]bool{"tool-group:t1": true}}
		got, want := cache.Transcript(items, theme, opts), Transcript(items, theme, opts)
		require.Thatf(t, got.FullText() == want.FullText() && len(got.Blocks) == len(want.Blocks), "%s cache differs from direct render", style)
		opts.Expanded = map[string]bool{"tool-group:t1": false}
		if got, want := cache.Transcript(items, theme, opts), Transcript(items, theme, opts); got.FullText() != want.FullText() {
			t.Fatalf("%s fold cache differs", style)
		}
	}
}

// UI structure that is not part of the content: leading spaces of a row.
func leading(row string) int { return len(row) - len(strings.TrimLeft(row, " ")) }

func TestMinimalToolResultHugsCallRow(t *testing.T) {
	items := []view.Item{
		{ID: "a", Role: "assistant", Text: "Start"},
		{ID: "t1", Role: "tool", ToolName: "bash", Arguments: json.RawMessage(`{"command":"ls"}`), Text: "OUT_A\n    OUT_B", HasResult: true},
		{ID: "t2", Role: "tool", ToolName: "read", Arguments: json.RawMessage(`{"path":"x.go"}`), Text: "x", HasResult: true},
		{ID: "b", Role: "assistant", Text: "Done"},
	}
	opts := Options{Width: 70, AssistantTitle: "M", Expanded: map[string]bool{"tool-group:t1": true, "t1": true}}
	for _, style := range []string{config.MessageStyle2, config.MessageStyle3} {
		doc := Transcript(items, styledTheme(style), opts)
		rows := areaRows(doc, opts.Width, styledTheme(style))
		raw := slices.Clone(rows)
		stripResultGuides(rows, styledTheme(style))
		call := -1
		for i, row := range rows {
			if strings.Contains(row, "bash") && strings.Contains(row, "ls") {
				call = i
			}
		}
		// The bash view is the command, a gap, then the output.
		require.Thatf(t, call >= 0 && strings.Contains(rows[call+1], "ls") && leading(rows[call+1]) == 4 && strings.Contains(rows[call+3], "OUT_A") && leading(rows[call+3]) == 4, "%s result not directly under call at indent 4:\n%s", style, strings.Join(rows, "\n"))
		// Output's own indentation is kept on top of the UI indent.
		require.Thatf(t, strings.HasPrefix(strings.TrimRight(rows[call+4], " "), "        OUT_B"), "%s output indent changed: %q", style, rows[call+4])
		if style == config.MessageStyle3 {
			for n := call + 1; n < call+5; n++ {
				want := "  │ "
				if n == call+4 {
					want = "  └ "
				}
				require.Thatf(t, strings.HasPrefix(raw[n], want), "style3 guide row %d: %q", n-call, raw[n])
			}
			// The guide is dim decoration: copying the row yields only its text.
			for y := 0; y < doc.LineCount(); y++ {
				if line := doc.Line(y); strings.Contains(line, "OUT_A") && !strings.Contains(line, "bash") {
					require.Thatf(t, strings.Contains(line, paint("│ ", visualDim(styledTheme(style)))), "guide not dim: %q", line)
					span, _ := doc.Span(y)
					got := ansi.Strip(ansi.Cut(line, span.Start, span.End))
					require.Thatf(t, got == "OUT_A", "copy includes the guide: %q", got)
				}
			}
		}
		// The next call follows the result without a gap.
		require.Thatf(t, strings.Contains(rows[call+5], "read"), "%s blank rows around result:\n%s", style, strings.Join(rows, "\n"))
		for _, b := range doc.Blocks {
			switch b.ID {
			case "t1":
				require.Thatf(t, b.Start == call && b.End == call+5, "%s t1 block %+v call %d", style, b, call)
			case "t2":
				require.Thatf(t, strings.Contains(rows[b.Start], "read"), "%s t2 block row %q", style, rows[b.Start])
			}
		}
	}
}

func hasPrivateUse(s string) bool {
	for _, r := range s {
		if r >= 0xe000 && r <= 0xf8ff || r >= 0xf0000 {
			return true
		}
	}
	return false
}

func TestMinimalHeadingsAndStats(t *testing.T) {
	stats := "↑21.4k ↓3.2k · 58.4 TPS · 29.4s"
	items := []view.Item{
		{ID: "u", Role: "user", Text: "hi"},
		{ID: "a", Role: "assistant", Text: "answer"},
		{ID: "n", Role: "custom_note", Text: "note body"},
	}
	for _, style := range []string{config.MessageStyle2, config.MessageStyle3} {
		doc := Transcript(items, styledTheme(style), Options{Width: 60, AssistantTitle: "Claude", AssistantStats: map[string]string{"a": stats}})
		rows := areaRows(doc, 60, styledTheme(style))
		heading, footer := -1, -1
		for i, row := range rows {
			require.Thatf(t, !hasPrivateUse(row) && !strings.ContainsAny(row, boxRunes), "%s decorated row %q", style, row)
			if strings.Contains(row, "◈ Claude") {
				heading = i
			}
			if strings.Contains(row, stats) {
				footer = i
			}
		}
		require.Thatf(t, heading >= 0 && strings.HasSuffix(strings.TrimSpace(rows[heading]), "◈ Claude"), "%s heading %q", style, rows)
		require.Thatf(t, footer > heading+1 && strings.Contains(rows[footer-1], "answer"), "%s metrics row not under the reply: %q", style, rows)
		// Headings, metrics and gaps are decoration, never copied.
		for i, row := range rows {
			span, _ := doc.Span(i)
			text := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(row), "▎ "))
			decoration := i == heading || i == footer || text == "" || text == "You" || text == "custom_note"
			require.Thatf(t, decoration != span.Content || (text == "" && span.Start == span.End && span.Content && i > heading && i < footer), "%s row %d %q span %+v", style, i, row, span)
		}
		require.That(t, strings.Contains(doc.FullText(), "note body"), "unknown role body missing")
	}
}

func TestMinimalNarrowKeepsDuration(t *testing.T) {
	doc := Transcript([]view.Item{{ID: "a", Role: "assistant", Text: "x"}}, styledTheme(config.MessageStyle2), Options{Width: 10, AssistantTitle: "A very long model", AssistantStats: map[string]string{"a": "12.5s"}})
	require.Thatf(t, strings.Contains(ansi.Strip(doc.FullText()), "12.5s"), "duration lost:\n%s", ansi.Strip(doc.FullText()))
	checkWidth(t, doc.FullText(), 10)
}

func TestMinimalToolHeaders(t *testing.T) {
	items := []view.Item{
		{ID: "a", Role: "assistant", Text: "go"},
		{ID: "t1", Role: "tool", ToolName: "bash", Arguments: json.RawMessage(`{"command":"ls"}`), Text: "x", HasResult: true, EstimatedTokens: 1200},
		{ID: "t2", Role: "tool", ToolName: "read", Arguments: json.RawMessage(`{"path":"y"}`), Text: "y", HasResult: true},
	}
	opts := Options{Width: 70, AssistantTitle: "M", Expanded: map[string]bool{"tool-group:t1": true}}
	rows := areaRows(Transcript(items, styledTheme(config.MessageStyle2), opts), opts.Width, styledTheme(config.MessageStyle2))
	var call, group string
	for _, row := range rows {
		if strings.Contains(row, "calls") {
			group = row
		}
		if strings.Contains(row, "bash") && strings.Contains(row, "ls") {
			call = row
		}
	}
	require.Thatf(t, strings.Contains(group, "2 calls  1 bash · 1 read"), "group row %q", group)
	require.Thatf(t, strings.HasSuffix(call, "ls · x ≈1.2k tok"), "badge not adjacent to summary: %q", call)
	// style1 keeps its compact header (no badge below 80 columns).
	legacy := ansi.Strip(Transcript(items, styledTheme(config.MessageStyle1), opts).FullText())
	require.Thatf(t, !strings.Contains(legacy, "tok") && strings.Contains(legacy, "2 calls · 1bash  1read"), "style1 changed:\n%s", legacy)
}

func TestMinimalMarginsAndOwnerMarkers(t *testing.T) {
	items := []view.Item{
		{ID: "u", Role: "user", Text: "see [image1] https://example.com/u", Images: []view.Image{{Data: "x"}}},
		{ID: "a", Role: "assistant", Text: "reply https://example.com/a\n\n```\n    keep\n```"},
		{ID: "s", Role: "system", Text: "note"},
	}
	const width = 60
	opts := Options{Width: width, AssistantTitle: "M"}
	for _, style := range []string{config.MessageStyle2, config.MessageStyle3} {
		theme := styledTheme(style)
		doc := Transcript(items, theme, opts)
		var cache TranscriptCache
		require.Thatf(t, cache.Transcript(items, theme, opts).FullText() == doc.FullText(), "%s cached layout differs", style)
		checkWidth(t, doc.FullText(), width)
		rows := strings.Split(ansi.Strip(doc.FullText()), "\n")
		owner := map[int]string{}
		for _, b := range doc.Blocks {
			role := b.Role
			if role != "user" && role != "system" {
				role = "assistant"
			}
			for r := b.Start; r < b.End; r++ {
				owner[r] = role
			}
		}
		for r, row := range rows {
			if owner[r] == "" { // An assistant heading sits above its blocks.
				owner[r] = owner[r+1]
			}
			if row == "" {
				continue // Gaps between sections carry no marker.
			}
			margin, areaEnd, _ := MessageColumns(width, theme)
			left, right := ansi.Cut(row, 0, margin), ""
			if ansi.StringWidth(row) > areaEnd {
				right = ansi.Cut(row, areaEnd, width)
			}
			wantLeft, wantRight := strings.Repeat(" ", margin), ""
			if style == config.MessageStyle3 {
				switch owner[r] {
				case "assistant", "system":
					require.Thatf(t, strings.HasPrefix(row, " ▎ "), "%s %s marker %q", style, owner[r], row)
					span, ok := doc.Span(r)
					require.Thatf(t, !ok || !span.Content || span.End <= span.Start || span.Start >= margin+2, "%s row %d selection covers the marker: %+v", style, r, span)
				case "user":
					require.Thatf(t, strings.Contains(row, "▎ ") && !strings.Contains(left, "▎ "), "%s user marker not beside bubble: %q", style, row)
				}
			}
			require.Thatf(t, left == wantLeft && !(right != wantRight && !(wantRight == "" && strings.TrimSpace(right) == "")), "%s row %d (%s) margins %q/%q: %q", style, r, owner[r], left, right, row)
			span, ok := doc.Span(r)
			require.Thatf(t, !ok || !span.Content || span.End <= span.Start || span.Start >= margin, "%s row %d selection starts in the margin: %+v", style, r, span)
		}
		require.Thatf(t, strings.Contains(doc.FullText(), "    keep"), "%s lost code indentation", style)
		// Click targets and image links point at their text, inside the margins.
		for _, want := range []string{"https://example.com/u", "https://example.com/a"} {
			found := false
			for r, row := range rows {
				if at := strings.Index(row, want); at >= 0 {
					cell := ansi.StringWidth(row[:at])
					if got, ok := doc.MessageTargetAt(r, cell+1); !ok || !strings.Contains(got.Text, "example.com") {
						t.Fatalf("%s target %q at %d,%d: %q %v", style, want, r, cell, got.Text, ok)
					}
					found = true
				}
			}
			require.Thatf(t, found, "%s missing %q", style, want)
		}
		require.Thatf(t, len(doc.ImageLinks) == 1, "%s image links %+v", style, doc.ImageLinks)
		link := doc.ImageLinks[0]
		if got := ansi.Cut(rows[link.Row], link.Start, link.End); got != "[image1]" {
			t.Fatalf("%s image link covers %q", style, got)
		}
		// Queued messages share the user's margins and marker.
		for _, row := range strings.Split(ansi.Strip(strings.Join(QueuedInputs([]QueueEntry{{Text: "later"}}, "alt+up", width, 9, theme), "\n")), "\n") {
			require.Thatf(t, row == "" || strings.HasPrefix(row, "  ") && (style == config.MessageStyle3) == strings.Contains(row, "▎ ") && !strings.Contains(row, "▕"), "%s queued row %q", style, row)
		}
	}
	// style1 and narrow panes keep the full width.
	for _, theme := range []config.Theme{styledTheme(config.MessageStyle1), styledTheme("")} {
		require.That(t, messageMargin(width, theme) == 0, "bordered style got margins")
	}
	require.That(t, messageMargin(12, styledTheme(config.MessageStyle3)) == 1 && messageMargin(30, styledTheme(config.MessageStyle3)) == 1 && messageMargin(width, styledTheme(config.MessageStyle3)) == 1, "narrow margins")
	for _, w := range []int{1, 8, 15, 16, 39, 40} {
		checkWidth(t, Transcript(items, styledTheme(config.MessageStyle3), Options{Width: w}).FullText(), w)
	}
}

func TestStyle3AssistantWithoutBackground(t *testing.T) {
	theme := styledTheme(config.MessageStyle3)
	items := []view.Item{{ID: "a", Role: "assistant", Text: "**first**\n\nlast"}}
	for _, width := range []int{12, 60} {
		doc := Transcript(items, theme, Options{Width: width})
		rows := doc.Range(0, doc.LineCount())
		require.Thatf(t, len(rows) >= 4 && rows[len(rows)-1] == "", "missing message gap: %q", rows)
		for _, row := range rows[:len(rows)-1] {
			require.Thatf(t, !strings.Contains(row, "\x1b[48;") && strings.HasPrefix(ansi.Strip(row), " ▎ ") && ansi.StringWidth(row) <= width-1, "expected an unfilled assistant row with a marker at width %d: %q", width, row)
		}
	}
}

func TestStyle3SurfacePadding(t *testing.T) {
	theme := styledTheme(config.MessageStyle3)
	const width = 60
	items := []view.Item{
		{ID: "u", Role: "user", Text: "hello"},
		{ID: "a", Role: "assistant", Text: strings.Repeat("x", 200)},
	}
	doc := Transcript(items, theme, Options{Width: width, AssistantTitle: "M"})
	rows := doc.Range(0, doc.LineCount())
	for i, row := range rows {
		plain := ansi.Strip(row)
		if plain == "" {
			continue
		}
		require.Thatf(t, !strings.Contains(row, cardBackground(theme)) || ansi.StringWidth(row) == width && strings.HasSuffix(row, "\x1b[49m"), "user row %d does not end at the right edge: %q", i, plain)
		if strings.Contains(plain, "x") {
			// The marker sits one column inside the input frame's left border;
			// the wrap budget gives up that column, keeping one right padding cell.
			full := " ▎ " + strings.Repeat("x", width-4)
			require.Thatf(t, strings.Count(plain, "x") != width-4 || plain == full, "assistant padding %q", plain)
			require.Thatf(t, strings.Count(plain, "x") <= width-4 && strings.HasPrefix(plain, " ▎ x"), "assistant marker %q", plain)
		}
	}
	// The short user bubble fits "hello" plus "▎ " and one padding cell.
	got := strings.TrimLeft(ansi.Strip(rows[1]), " ")
	require.Thatf(t, got == "▎ hello ", "user bubble %q", got)
	require.That(t, strings.Contains(rows[1], cardBackground(theme)), "user bubble lacks the session background")
	span, _ := doc.Span(1)
	require.Thatf(t, ansi.Cut(ansi.Strip(rows[1]), span.Start, span.End) == "hello", "user span %+v", span)
	for r := range rows {
		if span, _ := doc.Span(r); span.Content && span.End > span.Start && strings.Contains(rows[r], "xxx") {
			got := ansi.Cut(ansi.Strip(rows[r]), span.Start, span.End)
			require.Thatf(t, strings.Trim(got, "x") == "", "assistant span %+v covers %q", span, got)
		}
	}
}

func TestStyle3UserMarkerAcrossBlankLines(t *testing.T) {
	theme := styledTheme(config.MessageStyle3)
	rows, spans := minimalFrame([]string{"first", "", "", "last"}, "You", 24, "user", true, 60, theme)
	require.Thatf(t, len(rows) == 6, "got %d rows; want title, four body rows, gap", len(rows))
	for i, row := range rows[:5] {
		require.Thatf(t, strings.HasPrefix(row, strings.Repeat(" ", 36)+cardBackground(theme)) && strings.HasSuffix(row, "\x1b[49m") && ansi.StringWidth(row) == 60, "missing or misplaced session highlight on row %d: %q", i, row)
		require.Thatf(t, strings.HasPrefix(ansi.Strip(row), strings.Repeat(" ", 36)+"▎ "), "misaligned or missing user marker on row %d: %q", i, row)
	}
	for _, span := range spans[2:4] {
		require.Thatf(t, span.Content && span.Start == 38 && span.End == span.Start, "blank body row must remain empty when copied: %+v", span)
	}
	require.That(t, rows[5] == "" && !spans[5].Content, "the gap between messages must stay unmarked")
}

func TestMinimalToolPreviewUsesCompactCap(t *testing.T) {
	item := view.Item{ID: "t", Role: "tool", ToolName: "bash", Arguments: json.RawMessage(`{"command":"` + strings.Repeat("很长参数", 40) + `"}`), EstimatedTokens: 1200}
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2, config.MessageStyle3} {
		row := toolCallHeader(item, false, styledTheme(style), 160)
		n := ansi.StringWidth(row)
		require.Thatf(t, n <= 80, "%s summary width %d: %q", style, n, ansi.Strip(row))
	}
	if row := ansi.Strip(toolCallHeader(item, false, styledTheme(config.MessageStyle2), 160)); !strings.Contains(row, "…") || !strings.HasSuffix(row, "≈1.2k tok") {
		t.Fatalf("minimal summary %q", row)
	}
}

// Assistant code shares the selected session background; user code keeps its own.
func TestAssistantCodeUsesSessionBackground(t *testing.T) {
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2, config.MessageStyle3} {
		theme := testTheme()
		theme.MessageStyle = style
		theme.CardBackground = "#283452"
		items := []view.Item{{ID: "a", Role: "assistant", Text: "Run `inline-x` now.\n\n```go\nblock_y := 1\n```"}}
		for _, row := range strings.Split(Transcript(items, theme, Options{Width: 80}).FullText(), "\n") {
			if plain := ansi.Strip(row); strings.Contains(plain, "inline-x") || strings.Contains(plain, "block_y") || strings.Contains(plain, "Copy") {
				require.Thatf(t, strings.Contains(row, strings.TrimPrefix(cardBackground(theme), "\x1b[")), "%s assistant code: %q", style, row)
				if !strings.Contains(plain, "inline-x") {
					require.Thatf(t, strings.Contains(row, " \x1b[49m"), "%s missing code padding: %q", style, row)
				}
			}
		}
	}
	theme := testTheme()
	theme.MessageStyle = config.MessageStyle1
	user := []view.Item{{ID: "u", Role: "user", Text: "Run `inline-x` now."}}
	text := Transcript(user, theme, Options{Width: 80}).FullText()
	c := surfaceColor("code", theme)
	require.That(t, strings.Contains(text, fmt.Sprintf("48;2;%d;%d;%dm", c[0], c[1], c[2])) && !strings.Contains(text, strings.TrimPrefix(cardBackground(theme), "\x1b[")), text)
}

func style1Items() []view.Item {
	return []view.Item{
		{ID: "u", Role: "user", Text: "hello"},
		{ID: "a", Role: "assistant", Text: "Start"},
		{ID: "t1", Role: "tool", ToolName: "bash", Arguments: json.RawMessage(`{"command":"ls"}`), Text: "OUT_A\n    OUT_B", HasResult: true},
		{ID: "c", Role: "tool", ToolName: "codemode", Arguments: json.RawMessage(`{"code":"return 1"}`), Text: "Script completed\nWall time 0.1 seconds\nOutput:\nCODE_OUT", HasResult: true},
		{ID: "b", Role: "assistant", Text: "Done"},
	}
}

func TestStyle1ActivityResultCopyExcludesGutter(t *testing.T) {
	items := style1Items()[:3] // turn ending in a tool, with the group itself folded
	doc := Transcript(items, styledTheme(config.MessageStyle1), Options{Width: 80, ShowToolActivity: true, Expanded: map[string]bool{"t1": true}})
	for n, row := range doc.Range(0, doc.LineCount()) {
		if plain := ansi.Strip(row); strings.Contains(plain, "│ OUT_A") || strings.Contains(plain, "└ OUT_A") {
			span, ok := doc.Span(n)
			require.Thatf(t, ok && span.Content && ansi.Strip(ansi.Cut(row, span.Start, span.End)) == "OUT_A", "activity result includes decoration: %q %+v", row, span)
			return
		}
	}
	t.Fatalf("activity result missing: %s", ansi.Strip(doc.FullText()))
}

func TestStyle1ToolResultsUseGutter(t *testing.T) {
	theme := styledTheme(config.MessageStyle1)
	opts := Options{Width: 80, AssistantTitle: "M", Expanded: map[string]bool{"tool-group:t1": true, "t1": true, "c": true}}
	for _, width := range []int{80, 40} {
		opts.Width = width
		doc := Transcript(style1Items(), theme, opts)
		checkWidth(t, doc.FullText(), width)
		rows := strings.Split(ansi.Strip(doc.FullText()), "\n")
		plain := strings.Join(rows, "\n")
		// Messages keep their frames; the call header is unchanged.
		require.Thatf(t, strings.Contains(plain, "╭") && strings.Contains(plain, "╰") && strings.Contains(plain, "bash"), "%d: message frames lost:\n%s", width, plain)
		for _, b := range doc.Blocks {
			if b.ID != "t1" && b.ID != "c" {
				continue
			}
			result := rows[b.Start+1 : b.End]
			require.Thatf(t, len(result) != 0, "%d: %s has no result rows", width, b.ID)
			for n, row := range result {
				inner := strings.TrimRight(strings.TrimSuffix(strings.TrimRight(row, " "), "│"), " ")
				inner = strings.TrimLeft(strings.TrimPrefix(inner, "│ "), " ")
				// One guide (│ … └ on the last row), no nested box or title.
				want := "│ "
				if n == len(result)-1 {
					want = "└ "
				}
				inner += " " // a blank result row is just the guide; its space was trimmed
				require.Thatf(t, strings.HasPrefix(inner, want) && !strings.ContainsAny(inner[len(want):], "╭╮╰╯┌┐└┘─"), "%d: %s result row %d %q", width, b.ID, n, row)
			}
			if b.ID == "t1" {
				// Output keeps its own indentation after the gutter.
				found := false
				for _, row := range result {
					found = found || strings.Contains(row, "│     OUT_B") || strings.Contains(row, "└     OUT_B")
				}
				require.Thatf(t, found, "%d: output indentation lost:\n%s", width, plain)
			}
		}
		require.Thatf(t, strings.Contains(plain, "CODE_OUT"), "%d: codemode output missing:\n%s", width, plain)
		// Copying a result row skips the decorative gutter.
		for y, row := range rows {
			if !strings.Contains(row, "OUT_A") {
				continue
			}
			span, ok := doc.Span(y)
			require.Thatf(t, ok && span.Content, "no span for %q", row)
			got := ansi.Strip(ansi.Cut(row, span.Start, span.End))
			require.Thatf(t, !strings.ContainsAny(got, "│└") && strings.Contains(got, "OUT_A"), "%d: copied %q from %q", width, got, row)
		}
	}
	// The zero style is the legacy bordered layout, distinct from style1.
	legacy := ansi.Strip(Transcript(style1Items(), styledTheme(""), opts).FullText())
	require.Thatf(t, !strings.Contains(legacy, "└ "), "zero style changed:\n%s", legacy)
}

func TestStyle1GutterMarkers(t *testing.T) {
	theme := styledTheme(config.MessageStyle1)
	dim := paint("│ ", visualDim(theme))
	end := paint("└ ", visualDim(theme))
	// A single row ends immediately.
	rows, spans := gutterFrame([]string{"only"}, 20, theme)
	require.Thatf(t, len(rows) == 1 && rows[0] == end+"only" && spans[0].Start == 2, "single row %q %+v", rows, spans)
	// Soft-wrapped and blank rows keep │; only the last displayed row gets └.
	rows, _ = gutterFrame([]string{strings.Repeat("x", 25), "", "tail"}, 12, theme)
	want := []string{dim + strings.Repeat("x", 10), dim + strings.Repeat("x", 10), dim + "xxxxx", dim, end + "tail"}
	require.Thatf(t, slices.Equal(rows, want), "rows %q want %q", rows, want)
}

func TestQueuedBubble(t *testing.T) {
	for _, width := range []int{1, 8, 20, 80} {
		rows := QueuedInputs([]QueueEntry{{Text: "first message"}, {Text: "second message"}}, "alt+up", width, 9, config.Theme{Language: i18n.Chinese})
		plain := ansi.Strip(strings.Join(rows, "\n"))
		require.Thatf(t, len(rows) <= 9, "queue exceeded height: %d", len(rows))
		checkRowsWidth(t, rows, width)
		if width == 80 {
			mustHave(t, plain, "你 · 排队中", "first message", "second message", "alt+up")
			require.That(t, strings.Count(plain, "你 · 排队中") == 1, "messages should share a bubble")
		}
	}
	if rows := QueuedInputs(nil, "alt+up", 80, 9, config.Theme{}); len(rows) != 0 {
		t.Fatal("empty queue should be hidden")
	}
	rows := QueuedInputs([]QueueEntry{{Text: strings.Repeat("line\n", 100)}, {Text: "last"}}, "alt+up", 80, 6, config.Theme{})
	require.That(t, len(rows) <= 6 && strings.Contains(ansi.Strip(strings.Join(rows, "\n")), "…"), "long queues should be compressed")
}

func TestQueueEntryLayout(t *testing.T) {
	entries := []QueueEntry{
		{Text: "A " + strings.Repeat("长", 1024), Detail: "codex · m"},
		{Text: "B second", Detail: "codex · m"},
	}
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2, config.MessageStyle3} {
		for _, w := range []int{1, 8, 20, 50, 80} {
			for _, limit := range []int{4, 6, 9} {
				rows := QueuedInputs(entries, "alt+up · edit first", w, limit, styledTheme(style))
				require.Thatf(t, len(rows) <= limit, "style %s width %d height %d: got %d rows", style, w, limit, len(rows))
				text := strings.Join(rows, "\n")
				checkWidth(t, text, w)
				if limit >= 6 && w >= 50 {
					mustHave(t, ansi.Strip(text), "A ", "B second", "alt+up")
				}
			}
		}
	}
}
