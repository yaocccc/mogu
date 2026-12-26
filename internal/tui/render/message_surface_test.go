package render

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func surfaceRGB(t *testing.T, sgr string) [3]float64 {
	t.Helper()
	var r, g, b int
	_, err := fmt.Sscanf(sgr, "\x1b[48;2;%d;%d;%dm", &r, &g, &b)
	require.Thatf(t, err == nil, "bad SGR %q", sgr)
	return [3]float64{float64(r), float64(g), float64(b)}
}

func TestMessageBackgroundAdaptsToTheme(t *testing.T) {
	t.Parallel()
	for _, bg := range []string{"#1e1e2e", "#fafafa", ""} {
		theme := config.Theme{MessageStyle: config.MessageStyle2, Background: bg, Text: "#c0c0c0", Accent: "#5fd7ff"}
		if bg == "#fafafa" {
			theme.Text = "#303030"
		}
		for _, kind := range []string{"tool", "edit", "worker"} {
			require.Thatf(t, messageBackground(kind, theme) == cardBackground(theme), "bg %q: %s should match the selected session", bg, kind)
		}
		require.That(t, messageBackground("assistant", theme) == "", "assistant painted")
		base, ok := themeRGB(bg)
		if !ok {
			base = [3]float64{24, 24, 28}
		}
		for _, kind := range []string{"user", "system"} {
			c := surfaceRGB(t, messageBackground(kind, theme))
			for i := range c {
				d := c[i] - base[i]
				require.Thatf(t, d <= 40 && d >= -40, "bg %q: surface %v too far from %v", bg, c, base)
			}
		}
	}
	for _, style := range []string{"", config.MessageStyle1, config.MessageStyle3} {
		theme := config.Theme{MessageStyle: style, Text: "#ffffff"}
		require.Thatf(t, messageBackground("user", theme) == "" && messageBackground("tool", theme) == "", "%q painted", style)
	}
}

func TestMinimalTokenBadgeBesideSummary(t *testing.T) {
	t.Parallel()
	item := view.Item{ID: "t", Role: "tool", ToolName: "bash", Arguments: json.RawMessage(`{"command":"ls"}`), HasResult: true, EstimatedTokens: 1200}
	for _, style := range []string{config.MessageStyle2, config.MessageStyle3} {
		theme := testTheme()
		theme.MessageStyle = style
		row := ansi.Strip(toolCallHeader(item, false, theme, 70))
		require.Thatf(t, strings.HasSuffix(row, "Empty result ≈1.2k tok") && !strings.HasSuffix(row, "  "), "%s call %q", style, row)
		group := ansi.Strip(toolGroupHeader([]view.Item{item, item}, false, theme, 70))
		require.Thatf(t, strings.HasSuffix(group, "2 bash ≈2.4k"), "%s group %q", style, group)
		checkWidth(t, toolCallHeader(item, false, theme, 20), 20)
	}
	theme := testTheme()
	theme.MessageStyle = config.MessageStyle1
	if row := ansi.Strip(toolCallHeader(item, false, theme, 70)); strings.Contains(row, "tok") {
		t.Fatalf("style1 changed: %q", row)
	}
}

func TestMessageFramesTouchWithoutAddedBlankRows(t *testing.T) {
	t.Parallel()
	items := []view.Item{{ID: "u", Role: "user", Text: "你好", MessageIndex: 1}, {ID: "a", Role: "assistant", Text: "Hello", MessageIndex: 2}, {ID: "s", Role: "system", Text: "Context compacted — earlier messages retained\nSummary", MessageIndex: 3}, {ID: "u2", Role: "user", Text: "Next", MessageIndex: 4}}
	doc := Transcript(items, testTheme(), Options{Width: 80, MessageCount: 4})
	for _, line := range strings.Split(ansi.Strip(doc.FullText()), "\n") {
		require.That(t, strings.TrimSpace(line) != "", "inserted gap between message frames")
	}
	require.That(t, doc.MessageCount == 4, "lost total")
	for i, b := range doc.Blocks {
		require.Thatf(t, b.MessageIndex == i+1, "wrong ordinal: %+v", b)
	}
	// A user paragraph separation remains part of its source, unlike frame gaps.
	paragraph := Transcript([]view.Item{{ID: "p", Role: "assistant", Text: "first\n\nsecond"}}, testTheme(), Options{Width: 80})
	require.That(t, strings.Contains(ansi.Strip(paragraph.FullText()), "first") && strings.Contains(ansi.Strip(paragraph.FullText()), "second"), "source paragraph lost")
}
func TestCollapsedToolGroupCarriesLastMessageOrdinal(t *testing.T) {
	t.Parallel()
	items := []view.Item{{ID: "t1", Role: "tool", ToolName: "read", Text: "a", MessageIndex: 2}, {ID: "t2", Role: "tool", ToolName: "read", Text: "b", MessageIndex: 3}, {ID: "a", Role: "assistant", Text: "after", MessageIndex: 4}}
	closed := Transcript(items, testTheme(), Options{Width: 80, MessageCount: 4})
	group := blockByID(t, closed, "tool-group:t1")
	require.That(t, group.MessageIndex == 3, "collapsed members not counted")
	opened := Transcript(items, testTheme(), Options{Width: 80, MessageCount: 4, ExpandTools: true})
	require.That(t, blockByID(t, opened, "tool-group:t1").MessageIndex == 0 && blockByID(t, opened, "t1").MessageIndex == 2 && blockByID(t, opened, "t2").MessageIndex == 3, "expanded group reported hidden future messages")
}

func TestShortBubbleFitsContentAndTitle(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		role, text, title string
		width             int
	}{
		{"user", "你好", " 你", 10}, {"user", "hi", " 你", 10}, {"user", "👩‍💻", " 你", 10},
		{"assistant", "你好", "󰧑 助手", 12}, {"assistant", "**hi**", "󰧑 助手", 12},
	} {
		for _, available := range []int{16, 60, 132} {
			d := Transcript([]view.Item{{ID: "short", Role: tc.role, Text: tc.text}}, zhTheme(), Options{Width: available})
			rows := strings.Split(ansi.Strip(d.FullText()), "\n")
			require.Thatf(t, len(rows) == 3, "%s %q got %d rows: %q", tc.role, tc.text, len(rows), rows)
			inset := 0
			if tc.role == "user" {
				inset = available - tc.width
			}
			for _, row := range rows {
				require.That(t, strings.HasPrefix(row, strings.Repeat(" ", inset)), "alignment changed")
				got := ansi.StringWidth(strings.TrimPrefix(row, strings.Repeat(" ", inset)))
				require.Thatf(t, got == tc.width, "%s width=%d want=%d: %q", tc.role, got, tc.width, row)
			}
			require.Thatf(t, strings.Contains(rows[0], "╭─ "+tc.title+" "), "title clipped: %q", rows[0])
			checkWidth(t, d.FullText(), available)
		}
	}
}

func TestBubbleMarkdownPaddingAndCodeIndentation(t *testing.T) {
	t.Parallel()
	d := Transcript([]view.Item{{ID: "code", Role: "assistant", Text: "```text\n    alpha  beta\n      gamma\n```"}}, testTheme(), Options{Width: 132})
	plain := ansi.Strip(d.FullText())
	require.Thatf(t, strings.Contains(plain, "    alpha  beta") && strings.Contains(plain, "      gamma"), "code spacing lost: %q", plain)
	for _, row := range strings.Split(plain, "\n") {
		require.Thatf(t, ansi.StringWidth(row) < 60, "Markdown padding still dominates bubble: %q", row)
	}
	colored := paint("  important  spacing   ", testTheme().Accent)
	rows, width := compactBubble([]string{colored}, "你", 80)
	require.Thatf(t, ansi.Strip(rows[0]) == "  important  spacing" && width == ansi.StringWidth("  important  spacing")+4 && strings.Contains(rows[0], "\x1b["), "unsafe padding trim: %#v %d", rows, width)
}

func TestSystemBubbleSynopsisAndBlockOffsets(t *testing.T) {
	t.Parallel()
	original := []view.Item{{ID: "u", Role: "user", Text: "你好"}, {ID: "s", Role: "system", Text: "Context compacted — earlier messages retained\n# Summary\nKeep important context.\nHIDDEN_FULL_SUMMARY"}, {ID: "a", Role: "assistant", Text: "A short answer"}, {ID: "t", Role: "tool", ToolName: "bash", Text: "tool output"}}
	saved := append([]view.Item(nil), original...)
	d := Transcript(original, testTheme(), Options{Width: 80})
	rows := strings.Split(ansi.Strip(d.FullText()), "\n")
	system := blockByID(t, d, "s")
	require.Thatf(t, system.End-system.Start == 3 && strings.HasPrefix(rows[system.Start], "╭─  system ") && strings.HasPrefix(rows[system.End-1], "╰"), "wrong System frame: %+v %q", system, rows)
	require.That(t, strings.Contains(rows[system.Start+1], "Context compacted · Keep important context.") && !strings.Contains(d.FullText(), "HIDDEN_FULL_SUMMARY"), "summary was lost or expanded")
	require.That(t, reflect.DeepEqual(original, saved), "source history mutated")
	previous := 0
	for _, b := range d.Blocks {
		require.Thatf(t, b.Start >= previous && b.End <= len(rows) && b.End > b.Start, "bad hit range: %+v", b)
		previous = b.End
	}
	tool := blockByID(t, d, "tool-group:t")
	require.That(t, strings.Contains(rows[tool.Start], "bash"), "tool click range changed after compact framing")
}

func TestCompactBubblesLongTextAndNarrowWidths(t *testing.T) {
	t.Parallel()
	for _, width := range []int{1, 8, 16, 60, 132} {
		for _, role := range []string{"user", "assistant", "system"} {
			unicodeItem := view.Item{ID: "unicode", Role: role, Text: "你好 é 👩‍💻"}
			d := Transcript([]view.Item{unicodeItem}, testTheme(), Options{Width: width})
			checkWidth(t, d.FullText(), width)
			require.Thatf(t, width < 16 || strings.Contains(ansi.Strip(d.FullText()), "你好 é 👩‍💻"), "Unicode content split or lost: %q", d.FullText())
		}
		for _, role := range []string{"user", "assistant", "system"} {
			text := "ASCII words with internal  spaces and a final marker END"
			if role != "system" {
				text = strings.Repeat("long words ", 30) + "END"
			}
			d := Transcript([]view.Item{{ID: "x", Role: role, Text: text}}, testTheme(), Options{Width: width})
			checkWidth(t, d.FullText(), width)
			require.Thatf(t, role == "system" || width < 8 || strings.Contains(ansi.Strip(d.FullText()), "END"), "long message truncated: width=%d role=%s", width, role)
		}
	}
}
