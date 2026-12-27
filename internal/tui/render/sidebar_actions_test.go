package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
)

func TestSidebarRecentsFooterRule(t *testing.T) {
	for _, height := range []int{20, 21, 36} {
		for _, count := range []int{5, 40} {
			sessions := make([]SessionRow, count+1)
			sessions[count] = SessionRow{Kind: "pager", Pager: HistoryLess}
			ctx := SidebarContext{RowCount: len(sessions)}
			for _, offset := range []int{0, 100} {
				ctx.HistoryOffset = offset
				l := SidebarGeometry(height, ctx)
				rows := sidebarRows(sessions, testTheme(), 30, height, ctx)
				rule := strings.Contains(ansi.Strip(rows[l.UsageRow-1]), strings.Repeat("─", 27))
				require.That(t, rule == (count == 40), l, rows[l.UsageRow-1])
				if rule {
					require.That(t, l.HistoryStart+l.HistoryCount == l.UsageRow-1, l)
				}
				if count == 5 || offset > 0 {
					require.That(t, strings.Contains(rows[l.HistoryStart+l.HistoryCount-1], "Show less"), l)
				}
			}
		}
	}
}

func TestSidebarHistoryScrollsToControls(t *testing.T) {
	sessions := make([]SessionRow, 41)
	sessions[40] = SessionRow{Kind: "pager", Pager: HistoryMore | HistoryLess}
	ctx := SidebarContext{RowCount: len(sessions)}
	for _, height := range []int{5, 36} {
		ctx.HistoryOffset = 0
		top := SidebarGeometry(height, ctx)
		require.That(t, top.HistoryStart+top.HistoryCount == top.UsageRow-Variant(height == 36, 1, 0), top)
		require.That(t, !strings.Contains(sidebarText(sessions, testTheme(), 36, height, ctx), "Load more"), top)
		ctx.HistoryOffset = 100
		bottom := SidebarGeometry(height, ctx)
		rows := sidebarRows(sessions, testTheme(), 36, height, ctx)
		require.That(t, strings.Contains(rows[bottom.UsageRow-1-Variant(height == 36, 1, 0)], "Load more"), bottom)
		require.That(t, bottom.HistoryOffset+bottom.HistoryCount == len(sessions), bottom)
	}
}

func TestSidebarHistoryOuterGutter(t *testing.T) {
	sessions := make([]SessionRow, 41)
	sessions[39] = SessionRow{Name: "recent", Age: "12m"}
	pager := SessionRow{Kind: "pager", Pager: HistoryMore | HistoryLess}
	sessions[40] = pager
	ctx := SidebarContext{RowCount: len(sessions), HistoryOffset: 100}
	l := SidebarGeometry(36, ctx)
	start, inner := SidebarContentBounds(36)
	rows := sidebarRows(sessions, testTheme(), 36, 36, ctx)
	col := start + inner
	actionRow := l.HistoryStart + l.HistoryCount - 1
	last := ansi.Strip(rows[actionRow-1])
	buttons := ansi.Strip(rows[actionRow])
	require.That(t, ansi.Cut(last, col-4, col) == "12m " && ansi.Cut(buttons, col-5, col) == "less ", last, buttons)
	for y := l.HistoryStart; y <= actionRow; y++ {
		line := ansi.Strip(rows[y])
		require.That(t, ansi.StringWidth(line) == 36 && strings.ContainsAny(ansi.Cut(line, 35, 36), "┃│"), line)
		require.That(t, ansi.Cut(line, 34, 35) == " ", line)
	}
	require.That(t, strings.HasSuffix(buttons, "┃"), buttons)
	require.That(t, SidebarRowActionAt(pager, inner, inner) == "" && SidebarRowActionAt(pager, inner, inner-1) == "less", inner)
	ctx.HistoryOffset = l.HistoryOffset - 1
	prev := SidebarGeometry(36, ctx)
	require.That(t, prev.HistoryCount == l.HistoryCount && !strings.Contains(sidebarRows(sessions, testTheme(), 36, 36, ctx)[actionRow], "Show less"), prev)
}

func TestSidebarHistoryActionViewport(t *testing.T) {
	sessions := make([]SessionRow, 41)
	sessions[40] = SessionRow{Kind: "pager", Pager: HistoryLess}
	for height := 1; height <= 48; height++ {
		ctx := SidebarContext{RowCount: len(sessions), HistoryOffset: 100}
		l := SidebarGeometry(height, ctx)
		require.That(t, l.HistoryOffset == len(sessions)-l.HistoryCount, l)
		end := Variant(l.UsageRow < 0, height, l.UsageRow) - Variant(l.footerRule, 1, 0)
		require.That(t, l.HistoryStart+l.HistoryCount == min(l.HistoryStart+len(sessions), end), l)
		rows := sidebarRows(sessions, testTheme(), 32, height, ctx)
		if l.HistoryCount > 0 {
			last := rows[l.HistoryStart+l.HistoryCount-1]
			require.That(t, strings.Contains(last, "Show less") && strings.HasSuffix(ansi.Strip(last), "┃") == (l.HistoryCount < len(sessions)), l, last)
		}
	}
}

func TestSidebarHeadingControls(t *testing.T) {
	for _, row := range []SessionRow{
		{Kind: "heading", Name: "Projects", Expanded: true, Grouping: true, Add: true},
		{Kind: "heading", Name: "Projects", Expanded: true, Grouping: true, Add: true, Hovered: true},
		{Kind: "project", Name: "中文项目", Actions: true, Add: true},
		{Kind: "project", Name: "中文项目", Expanded: true, Actions: true, Add: true, Hovered: true},
		{Kind: "project", Name: "Unassigned"},
	} {
		for inner := 0; inner <= 32; inner++ {
			line := ansi.Strip(compactSessionRows([]SessionRow{row}, inner, testTheme(), 0)[0])
			require.That(t, ansi.StringWidth(line) == inner, line)
			if inner >= 24 {
				require.That(t, strings.HasPrefix(line, Variant(row.Kind == "project", " ", "")+row.Name), line)
				require.That(t, strings.Contains(line, "+") == (row.Add && row.Hovered) && strings.Contains(line, "⋯") == (row.Actions && row.Hovered) && strings.Contains(line, "") == row.Grouping, line)
			}
			for x := -1; x <= inner; x++ {
				want := ""
				for icon, action := range map[string]string{"": "group", "⋯": "actions", "+": "add"} {
					if before, _, found := strings.Cut(line, icon); found && x >= ansi.StringWidth(before)-1 && x <= ansi.StringWidth(before)+1 {
						want = action
					}
				}
				require.That(t, SidebarRowActionAt(row, inner, x) == want, line, x, want)
			}
		}
	}
}

func TestSidebarHistoryLeftActionStaysAligned(t *testing.T) {
	for _, actions := range []HistoryAction{HistoryMore, HistoryMore | HistoryLess, HistoryLess} {
		ctx := SidebarContext{RowCount: 2}
		sessions := []SessionRow{{Name: "entry"}, {Kind: "pager", Pager: actions}}
		l := SidebarGeometry(36, ctx)
		rows := sidebarRows(sessions, zhTheme(), 30, 36, ctx)
		want := Variant(actions == HistoryLess, "↑ 收起", "↓ 加载更多")
		require.That(t, strings.HasPrefix(ansi.Strip(rows[l.HistoryStart+1]), "   "+want), rows[l.HistoryStart+1])
	}
}

func TestSidebarHistoryActions(t *testing.T) {
	for _, actions := range []HistoryAction{HistoryMore, HistoryLess, HistoryMore | HistoryLess} {
		ctx := SidebarContext{RowCount: 2}
		pager := SessionRow{Kind: "pager", Pager: actions}
		sessions := []SessionRow{{Name: "recent"}, pager}
		for _, height := range []int{8, 36} {
			l := SidebarGeometry(height, ctx)
			require.That(t, l.HistoryCount == 2, l)
			for _, width := range []int{1, 4, 9, 16, 32} {
				row := sidebarRows(sessions, testTheme(), width, height, ctx)[l.HistoryStart+1]
				require.That(t, ansi.StringWidth(row) == width, row)
				if width == 9 && actions == HistoryMore|HistoryLess {
					_, inner := SidebarContentBounds(width)
					require.That(t, strings.Contains(ansi.Strip(row), "↓") && strings.Contains(ansi.Strip(row), "↑"), row)
					require.That(t, SidebarRowActionAt(pager, inner, 1) == "more" && SidebarRowActionAt(pager, inner, inner-2) == "less", inner)
				}
				if width != 32 {
					continue
				}
				start, inner := SidebarContentBounds(width)
				zh := ansi.Strip(sidebarRows(sessions, zhTheme(), width, height, ctx)[l.HistoryStart+1])
				var previous string
				for x := -1; x <= inner; x++ {
					hit := SidebarRowActionAt(pager, inner, x)
					require.That(t, hit == "" || previous == "" || previous == hit, x)
					previous = hit
				}
				for action, label := range map[HistoryAction]string{HistoryMore: "↓ Load more", HistoryLess: "↑ Show less"} {
					line := ansi.Strip(row)
					i := strings.Index(line, label)
					want := actions&action != 0
					zhLabel := Variant(action == HistoryMore, "↓ 加载更多", "↑ 收起")
					require.That(t, (i >= 0) == want && strings.Contains(zh, zhLabel) == want, line, zh)
					if !want {
						continue
					}
					first := ansi.StringWidth(line[:i]) - start
					zhFirst := ansi.StringWidth(zh[:strings.Index(zh, zhLabel)]) - start
					if action == HistoryLess && actions&HistoryMore != 0 {
						require.That(t, first+ansi.StringWidth(label) == inner-1 && zhFirst+ansi.StringWidth(zhLabel) == inner-1, line, zh)
					} else {
						require.That(t, first == 2 && zhFirst == 2, line, zh)
					}
					focused := pager
					focused.Hover = action
					require.That(t, sidebarRows([]SessionRow{sessions[0], focused}, testTheme(), width, height, ctx)[l.HistoryStart+1] != row, label)
					focused.Busy = true
					for x := first - 1; x <= first+ansi.StringWidth(label); x++ {
						require.That(t, SidebarRowActionAt(pager, inner, x) == Variant(action == HistoryMore, "more", "less") && SidebarRowActionAt(focused, inner, x) == "", line, x)
					}
				}
			}
		}
	}
}
