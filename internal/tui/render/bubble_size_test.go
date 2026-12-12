package render

import (
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestShortBubbleFitsContentAndTitle(t *testing.T) {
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
				if got := ansi.StringWidth(strings.TrimPrefix(row, strings.Repeat(" ", inset))); got != tc.width {
					t.Fatalf("%s width=%d want=%d: %q", tc.role, got, tc.width, row)
				}
			}
			if !strings.Contains(rows[0], "╭─ "+tc.title+" ") {
				t.Fatalf("title clipped: %q", rows[0])
			}
			checkWidth(t, d.FullText(), available)
		}
	}
}

func TestBubbleMarkdownPaddingAndCodeIndentation(t *testing.T) {
	d := Transcript([]view.Item{{ID: "code", Role: "assistant", Text: "```text\n    alpha  beta\n      gamma\n```"}}, testTheme(), Options{Width: 132})
	plain := ansi.Strip(d.FullText())
	require.Thatf(t, strings.Contains(plain, "    alpha  beta") && strings.Contains(plain, "      gamma"), "code spacing lost: %q", plain)
	for _, row := range strings.Split(plain, "\n") {
		require.Thatf(t, ansi.StringWidth(row) < 60, "Markdown padding still dominates bubble: %q", row)
	}
	colored := paint("  important  spacing   ", testTheme().Accent)
	rows, width := compactBubble([]string{colored}, "你", 80)
	if ansi.Strip(rows[0]) != "  important  spacing" || width != ansi.StringWidth("  important  spacing")+4 || !strings.Contains(rows[0], "\x1b[") {
		t.Fatalf("unsafe padding trim: %#v %d", rows, width)
	}
}

func TestSystemBubbleSynopsisAndBlockOffsets(t *testing.T) {
	original := []view.Item{{ID: "u", Role: "user", Text: "你好"}, {ID: "s", Role: "system", Text: "Context compacted — earlier messages retained\n# Summary\nKeep important context.\nHIDDEN_FULL_SUMMARY"}, {ID: "a", Role: "assistant", Text: "A short answer"}, {ID: "t", Role: "tool", ToolName: "bash", Text: "tool output"}}
	saved := append([]view.Item(nil), original...)
	d := Transcript(original, testTheme(), Options{Width: 80})
	rows := strings.Split(ansi.Strip(d.FullText()), "\n")
	system := blockByID(t, d, "s")
	if system.End-system.Start != 3 || !strings.HasPrefix(rows[system.Start], "╭─  system ") || !strings.HasPrefix(rows[system.End-1], "╰") {
		t.Fatalf("wrong System frame: %+v %q", system, rows)
	}
	if !strings.Contains(rows[system.Start+1], "Context compacted · Keep important context.") || strings.Contains(d.FullText(), "HIDDEN_FULL_SUMMARY") {
		t.Fatal("summary was lost or expanded")
	}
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
	for _, width := range []int{1, 8, 16, 60, 132} {
		for _, role := range []string{"user", "assistant", "system"} {
			unicodeItem := view.Item{ID: "unicode", Role: role, Text: "你好 é 👩‍💻"}
			d := Transcript([]view.Item{unicodeItem}, testTheme(), Options{Width: width})
			checkWidth(t, d.FullText(), width)
			if width >= 16 && !strings.Contains(ansi.Strip(d.FullText()), "你好 é 👩‍💻") {
				t.Fatalf("Unicode content split or lost: %q", d.FullText())
			}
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
