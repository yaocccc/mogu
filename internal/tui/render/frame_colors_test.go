package render

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
	"github.com/yaocccc/mogu/internal/view"
)

func TestRoleFramesRemainCompactAndKeepOffsets(t *testing.T) {
	t.Parallel()
	items := []view.Item{{ID: "u", Role: "user", Text: "你好"}, {ID: "a", Role: "assistant", Text: "Hello"}, {ID: "s", Role: "system", Text: "Context compacted — earlier messages retained\nshort summary"}}
	doc := Transcript(items, zhTheme(), Options{Width: 60})
	rows := strings.Split(doc.FullText(), "\n")
	roles := []string{"user", "assistant", "system"}
	require.That(t, len(doc.Blocks) == 3, "missing message ranges")
	// Assistant range covers body; user/system ranges include their border.
	tops := []int{doc.Blocks[0].Start, doc.Blocks[1].Start - 1, doc.Blocks[2].Start}
	for i, kind := range roles {
		require.Thatf(t, strings.Contains(rows[tops[i]], gradientCorner(kind, "╭")), "wrong %s palette: %q", kind, rows[tops[i]])
	}
	userTop := strings.TrimLeft(ansi.Strip(rows[tops[0]]), " ")
	require.Thatf(t, ansi.StringWidth(userTop) == 10 && strings.Contains(userTop, " 你"), "short user bubble grew: %q", userTop)
	require.That(t, strings.HasPrefix(rows[tops[2]], gradientCorner("system", "╭")), "System no longer left aligned")
	for _, width := range []int{1, 8, 16, 60, 132} {
		checkWidth(t, Transcript(items, testTheme(), Options{Width: width}).FullText(), width)
	}
}
func TestGradientToolFrameRetainsCodemodeTokenTitle(t *testing.T) {
	t.Parallel()
	item := view.Item{ID: "c", Role: "tool", ToolName: "codemode", HasResult: true, Error: true, EstimatedTokens: 12000, Arguments: json.RawMessage(`{"code":"text(42)"}`), Text: "failed"}
	rows := toolBody(item, testTheme(), Options{ExpandTools: true}, 60)
	require.Thatf(t, strings.HasPrefix(rows[1], gradientCorner("codemode", "┌")), "codemode gradient missing: %q", rows[1])
	require.That(t, strings.Contains(rows[1], tokenBadge(12000, testTheme())), "lost red token title")
	require.That(t, strings.Contains(rows[0], paint("✗", testTheme().Error)), "lost error status")
	require.That(t, strings.HasPrefix(rows[2], "\x1b[38;2;"), "tool side gradient missing")
	plain := view.Item{ID: "r", Role: "tool", ToolName: "read", Text: "ok", HasResult: true}
	single := toolBody(plain, testTheme(), Options{ExpandTools: true}, 60)
	require.That(t, strings.HasPrefix(single[1], gradientCorner("tool", "╭")), "ordinary tool gradient missing")
}

func gradientCorner(kind, glyph string) string {
	corners, _ := frames.Palette("pi", kind)
	c := corners[0]
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm%s\x1b[39m", c[0], c[1], c[2], glyph)
}

func TestFrameGradientPreservesStyledBodyAndUnicodeTitle(t *testing.T) {
	t.Parallel()
	body := "\x1b[48;2;82;85;88m\x1b[1m你好 e\u0301 👩‍💻\x1b[22m\x1b[49m"
	rows, spans := frameContent([]string{body}, "模型 e\u0301 👩‍💻", 32, "assistant", true, 40)
	require.That(t, strings.Contains(rows[0], "模型 e\u0301 👩‍💻") && strings.Contains(rows[1], body), "gradient damaged a Unicode title or body styling")
	for _, row := range rows {
		require.That(t, ansi.StringWidth(row) == 40 && strings.HasPrefix(row, strings.Repeat(" ", 8)), "right-aligned frame geometry changed")
	}
	require.That(t, spans[1].Content && spans[1].Start == 10, "selection geometry changed")
}

func TestExpandedToolHasSeparateTransparentFrame(t *testing.T) {
	t.Parallel()
	item := view.Item{ID: "tool:read-1", Role: "tool", ToolName: "read", Arguments: json.RawMessage(`{"path":"src/main.go"}`), Text: "FIRST_LINE\n第二行 é 👩‍💻\nLAST_LINE"}
	for _, width := range []int{20, 60, 80, 132} {
		rows := toolBody(item, testTheme(), Options{Expanded: map[string]bool{item.ID: true}}, width)
		plain := strings.Split(ansi.Strip(strings.Join(rows, "\n")), "\n")
		require.Thatf(t, strings.HasPrefix(plain[0], "⌄ ✓ read") && !strings.ContainsAny(plain[0], "╭╮│"), "invocation must remain outside result frame: %q", plain[0])
		require.Thatf(t, strings.HasPrefix(plain[1], "╭─ read") && strings.HasSuffix(plain[1], "╮") && strings.HasPrefix(plain[len(plain)-1], "╰"), "missing result frame: %q", plain)
		for _, row := range plain[2 : len(plain)-1] {
			require.Thatf(t, strings.HasPrefix(row, "│") && strings.HasSuffix(row, "│"), "unframed result row: %q", row)
		}
		all := strings.Join(rows, "\n")
		checkWidth(t, all, width)
		require.That(t, strings.Contains(all, "FIRST_LINE") && strings.Contains(all, "LAST_LINE"), "framing lost output")
	}
	collapsed := toolBody(item, testTheme(), Options{}, 60)
	require.That(t, len(collapsed) == 1 && !strings.ContainsAny(ansi.Strip(collapsed[0]), "╭╮│"), "collapsed tool should remain a single invocation row")
}
func TestGroupedExpandedToolFrameHitRange(t *testing.T) {
	t.Parallel()
	items := toolFixture()
	opts := Options{Width: 60, Expanded: map[string]bool{"tool-group:t1": true, "t2": true}}
	doc := Transcript(items, testTheme(), opts)
	rows := strings.Split(ansi.Strip(doc.FullText()), "\n")
	child := blockByID(t, doc, "t2")
	group := blockByID(t, doc, "tool-group:t1")
	require.That(t, group.End <= child.Start && child.Expanded, "group/child hit areas overlap")
	body := strings.Join(rows[child.Start:child.End], "\n")
	require.Thatf(t, strings.Contains(body, "╭─ read ") && strings.Contains(body, "SECOND_OUTPUT") && strings.Contains(rows[child.End-1], "╰"), "child hit area must include complete result frame: %q", body)
	checkWidth(t, doc.FullText(), 60)
	for _, width := range []int{1, 4, 8, 12, 16} {
		checkWidth(t, Transcript(items, testTheme(), Options{Width: width, ExpandTools: true}).FullText(), width)
	}
}
