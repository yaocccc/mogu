package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
)

func TestSidebarNewRowActionsMatchHits(t *testing.T) {
	theme := testTheme()
	for width := 0; width <= 40; width++ {
		idle := sidebarNewRow(width, "", theme)
		if got := ansi.StringWidth(idle); got != width {
			t.Fatalf("width %d: idle row is %d wide", width, got)
		}
		plain := ansi.Strip(idle)
		hasMore := width >= sidebarNewActionsWidth
		require.Thatf(t, !strings.Contains(plain, projectMoreLabel) && !strings.Contains(plain, ">_"), "width %d: idle row shows an action: %q", width, plain)
		require.Thatf(t, width < 18 || strings.HasPrefix(plain, "+ New session"), "width %d: label lost: %q", width, plain)
		require.Thatf(t, width < 3 || strings.HasPrefix(plain, "+ "), "width %d: chat label must lead: %q", width, plain)
		// Hovering the label changes nothing; only the trailing area reveals ⋯.
		if chat := sidebarNewRow(width, SidebarNewChat, theme); chat != idle {
			t.Fatalf("width %d: chat hover restyled the row: %q", width, chat)
		}
		more := sidebarNewRow(width, SidebarNewMore, theme)
		if got := ansi.StringWidth(more); got != width {
			t.Fatalf("width %d: hovered row is %d wide", width, got)
		}
		mplain := ansi.Strip(more)
		if hasMore != strings.HasSuffix(mplain, projectMoreLabel) || strings.Contains(mplain, ">_") || hasMore && ansi.Cut(mplain, 0, width-sidebarNewMoreCells) != ansi.Cut(plain, 0, width-sidebarNewMoreCells) {
			t.Fatalf("width %d: more hover %q (idle %q)", width, mplain, plain)
		}
		for _, row := range []string{idle, more} {
			require.Thatf(t, !strings.Contains(row, "\x1b[48;") && !strings.Contains(row, "\x1b[49m"), "width %d: background painted: %q", width, row)
		}
		for column := range width {
			action := SidebarNewHit(width, column)
			switch {
			case !hasMore && action != SidebarNewChat:
				t.Fatalf("width %d column %d: a narrow row is only chat, got %q", width, column, action)
			case hasMore && column >= width-sidebarNewMoreCells && action != SidebarNewMore:
				t.Fatalf("width %d column %d: want more, got %q", width, column, action)
			case hasMore && column < width-sidebarNewMoreCells && action != SidebarNewChat:
				t.Fatalf("width %d column %d: want chat, got %q", width, column, action)
			}
		}
		require.Thatf(t, !hasMore || ansi.Cut(mplain, width-1, width) == projectMoreLabel, "width %d: ⋯ must sit inside its hit area: %q", width, mplain)
		for _, column := range []int{-1, width} {
			require.Thatf(t, SidebarNewHit(width, column) == "", "width %d column %d: hit outside the row", width, column)
		}
	}
}

// Revealing ⋯ keeps the original New session row and its neighbors.
func TestSidebarNewRowKeepsLayout(t *testing.T) {
	sessions := []SessionRow{{ID: "1", Name: "Main", Status: "idle"}}
	for _, onLeft := range []bool{true, false} {
		ctx := SidebarContext{OnLeft: onLeft, History: []string{"recent"}}
		layout := SidebarGeometry(30, ctx)
		idle := strings.Split(Sidebar(sessions, testTheme(), 36, 30, ctx), "\n")
		ctx.NewHover = SidebarNewChat
		chat := strings.Split(Sidebar(sessions, testTheme(), 36, 30, ctx), "\n")
		ctx.NewHover = SidebarNewMore
		hovered := strings.Split(Sidebar(sessions, testTheme(), 36, 30, ctx), "\n")
		if layout != SidebarGeometry(30, ctx) || layout.ProjectRow != 0 || layout.NewRow != SidebarNewRow+SidebarHistoryRows || layout.OpenStart != layout.NewRow+2 {
			t.Fatalf("hover moved the layout: %+v", layout)
		}
		for i := range idle {
			if chat[i] != idle[i] || i != layout.NewRow && idle[i] != hovered[i] {
				t.Fatalf("hover changed row %d: %q", i, ansi.Strip(hovered[i]))
			}
			if ansi.StringWidth(hovered[i]) != 36 {
				t.Fatalf("row %d is %d wide", i, ansi.StringWidth(hovered[i]))
			}
		}
		start, inner := SidebarContentBounds(36, onLeft)
		plain := ansi.Strip(idle[layout.NewRow])
		require.Thatf(t, ansi.Cut(plain, start, start+13) == "+ New session" && !strings.Contains(plain, projectMoreLabel), "idle New session row %q", plain)
		if got := ansi.Cut(ansi.Strip(hovered[layout.NewRow]), start+inner-1, start+inner); got != projectMoreLabel || strings.Contains(hovered[layout.NewRow], "\x1b[48;") {
			t.Fatalf("hovered New session row %q", ansi.Strip(hovered[layout.NewRow]))
		}
		for _, row := range []int{layout.NewRow - 1, layout.NewRow + 1} {
			if strings.Trim(ansi.Strip(idle[row]), "│ ") != "" {
				t.Fatalf("row %d next to New session must stay blank: %q", row, ansi.Strip(idle[row]))
			}
		}
		if strings.Contains(strings.Join(idle, "\n"), "WORKSPACE") || strings.Contains(ansi.Strip(idle[layout.NewRow+1]), "─") {
			t.Fatal("toolbar or divider returned")
		}
	}
}
