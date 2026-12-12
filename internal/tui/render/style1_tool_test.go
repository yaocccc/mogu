package render

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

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
		if !strings.Contains(plain, "╭") || !strings.Contains(plain, "╰") || !strings.Contains(plain, "bash") {
			t.Fatalf("%d: message frames lost:\n%s", width, plain)
		}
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
				if !strings.HasPrefix(inner, want) || strings.ContainsAny(inner[len(want):], "╭╮╰╯┌┐└┘─") {
					t.Fatalf("%d: %s result row %d %q", width, b.ID, n, row)
				}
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
			if got := ansi.Strip(ansi.Cut(row, span.Start, span.End)); strings.ContainsAny(got, "│└") || !strings.Contains(got, "OUT_A") {
				t.Fatalf("%d: copied %q from %q", width, got, row)
			}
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
	require.Thatf(t, len(rows) == len(want), "rows %q", rows)
	for i := range want {
		if rows[i] != want[i] {
			t.Fatalf("row %d %q want %q", i, rows[i], want[i])
		}
	}
}
