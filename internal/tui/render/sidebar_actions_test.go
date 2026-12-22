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
			ctx := SidebarContext{ProjectCwd: "/project", History: make([]string, count), HistoryActions: HistoryLess}
			for _, offset := range []int{0, 100} {
				ctx.HistoryOffset = offset
				l := SidebarGeometry(height, ctx)
				rows := sidebarRows(nil, testTheme(), 30, height, ctx)
				rule := strings.Contains(ansi.Strip(rows[l.UsageRow-1]), strings.Repeat("─", 27))
				require.That(t, rule == (height <= 21 || count == 40), l, rows[l.UsageRow-1])
				if rule {
					require.That(t, l.HistoryStart+l.HistoryVisible == l.UsageRow-1, l)
				}
				if count == 5 || offset > 0 {
					require.That(t, l.HistoryActionRow == l.HistoryStart+l.HistoryVisible-1, l)
				}
			}
		}
	}
}

func TestSidebarHistoryScrollsToControls(t *testing.T) {
	ctx := SidebarContext{History: make([]string, 40), HistoryActions: HistoryMore | HistoryLess}
	for i := range ctx.History {
		ctx.History[i] = "recent"
	}
	for _, height := range []int{5, 36} {
		ctx.HistoryOffset = 0
		top := SidebarGeometry(height, ctx)
		require.That(t, top.HistoryActionRow == -1 && top.HistoryStart+top.HistoryCount == top.UsageRow-Variant(height == 36, 1, 0), top)
		require.That(t, !strings.Contains(sidebarText(nil, testTheme(), 36, height, ctx), "Load more"), top)
		ctx.HistoryOffset = 100
		bottom := SidebarGeometry(height, ctx)
		require.That(t, bottom.HistoryActionRow == bottom.UsageRow-1-Variant(height == 36, 1, 0), bottom)
		require.That(t, bottom.HistoryOffset+bottom.HistoryCount == len(ctx.History), bottom)
	}
}

func TestSidebarHistoryOuterGutter(t *testing.T) {
	ctx := SidebarContext{History: make([]string, 40), HistoryMeta: make([]SidebarHistoryMeta, 40), HistoryActions: HistoryMore | HistoryLess, HistoryOffset: 100}
	ctx.History[39], ctx.HistoryMeta[39].Age = "recent", "12m"
	for _, left := range []bool{true, false} {
		ctx.OnLeft = left
		l := SidebarGeometry(36, ctx)
		start, inner := SidebarContentBounds(36, left)
		rows := sidebarRows(nil, testTheme(), 36, 36, ctx)
		col := start + inner
		last := ansi.Strip(rows[l.HistoryStart+l.HistoryCount-1])
		buttons := ansi.Strip(rows[l.HistoryActionRow])
		require.That(t, ansi.Cut(last, col-4, col) == "12m " && ansi.Cut(buttons, col-5, col) == "less ", last, buttons)
		for y := l.HistoryStart; y <= l.HistoryActionRow; y++ {
			line := ansi.Strip(rows[y])
			require.That(t, ansi.StringWidth(line) == 36 && strings.ContainsAny(ansi.Cut(line, 35, 36), "┃│"), line)
			if left {
				require.That(t, ansi.Cut(line, 34, 35) == " ", line)
			}
		}
		require.That(t, strings.HasSuffix(buttons, "┃"), buttons)
		require.That(t, HistoryActionAt(ctx, inner, inner) == 0 && HistoryActionAt(ctx, inner, inner-1) == HistoryLess, inner)
		ctx.HistoryOffset = l.HistoryOffset - 1
		prev := SidebarGeometry(36, ctx)
		require.That(t, prev.HistoryActionRow == -1 && prev.HistoryCount == l.HistoryCount+1 && prev.HistoryVisible == l.HistoryVisible, prev)
		ctx.HistoryOffset = 100
	}
}

func TestSidebarHistoryActionViewport(t *testing.T) {
	ctx := SidebarContext{History: make([]string, 40), HistoryActions: HistoryLess, HistoryOffset: 100, OpenCount: 3}
	for height := 1; height <= 48; height++ {
		l := SidebarGeometry(height, ctx)
		plain := ctx
		plain.HistoryActions = 0
		base := SidebarGeometry(height, plain)
		require.That(t, base.HistoryActionRow == -1 && l.UsageRow == base.UsageRow, l)
		require.That(t, l.HistoryOffset == l.HistoryTotal-l.HistoryVisible, l)
		end := Variant(l.UsageRow < 0, height, l.UsageRow) - Variant(l.footerRule, 1, 0)
		if base.HistoryCount == 0 {
			require.That(t, l.HistoryActionRow == -1 && l.HistoryCount == base.HistoryCount, l)
		} else if base.HistoryCount == 1 {
			require.That(t, l.HistoryCount == 0 && l.HistoryActionRow == l.HistoryStart && l.HistoryActionRow == end-1, l)
		} else {
			require.That(t, l.HistoryCount > 0 && l.HistoryActionRow == l.HistoryStart+l.HistoryCount+Variant(height >= 21, 1, 0) && l.HistoryActionRow == end-1, l)
		}
	}
	ctx.OpenCount = 8
	preview := ctx
	preview.History, preview.HistoryActions = ctx.History[:5], HistoryMore
	for _, height := range []int{22, 24, 28, 48} {
		l, p := SidebarGeometry(height, ctx), SidebarGeometry(height, preview)
		require.That(t, height < 24 || p.HistoryCount == len(preview.History), p)
		require.That(t, l.OpenCount == min(8, (height-19)/2) && l.HistoryStart == p.HistoryStart, l, p)
	}
	ctx.OpenCount = 0
	l := SidebarGeometry(36, ctx)
	require.That(t, l.HistoryCount > 10 && l.HistoryOffset == len(ctx.History)-l.HistoryCount, l)
	for _, extra := range []int{0, 1} {
		ctx.History = make([]string, l.HistoryCount+extra)
		rows := sidebarRows(nil, testTheme(), 32, 36, ctx)
		require.That(t, strings.Contains(ansi.Strip(rows[l.HistoryActionRow-2]), "┃") == (extra == 1), l)
		require.That(t, strings.Contains(ansi.Strip(rows[l.HistoryActionRow]), "Show less"), l)
	}
}

func TestSidebarEmptyActiveYieldsToPreview(t *testing.T) {
	for _, tc := range []struct{ height, slots int }{{36, 3}, {24, 3}, {22, 3}, {21, 3}, {20, 3}, {17, 3}, {15, 3}, {14, 1}, {13, 1}, {12, 0}, {11, 0}} {
		ctx := SidebarContext{ProjectCwd: "/project", History: []string{"one", "two", "three", "four", "five"}, HistoryActions: HistoryMore}
		l := SidebarGeometry(tc.height, ctx)
		rows := sidebarRows(nil, zhTheme(), 30, tc.height, ctx)
		require.That(t, l.HistoryCount == 5 && l.HistoryActionRow == l.HistoryStart+5+Variant(tc.height >= 22, 1, 0) && l.UsageRow == tc.height-1, tc, l)
		require.That(t, strings.Contains(rows[l.HistoryActionRow], "↓ 加载更多"), tc, l)
		if tc.height >= 22 {
			require.That(t, strings.Trim(ansi.Strip(rows[l.HistoryActionRow-1]), " │") == "", tc, l)
		}
		require.That(t, l.emptyRows == tc.slots, tc, l)
		require.That(t, strings.Contains(strings.Join(rows, ""), "暂无活跃会话") == (tc.slots > 0), tc)
		for i := range l.HistoryCount {
			require.That(t, !strings.Contains(rows[l.HistoryStart+i], "┃"), tc)
		}
	}
}

func TestSidebarHistoryLeftActionStaysAligned(t *testing.T) {
	for _, actions := range []HistoryAction{HistoryMore, HistoryMore | HistoryLess, HistoryLess} {
		ctx := SidebarContext{OnLeft: true, History: []string{"entry"}, HistoryActions: actions}
		l := SidebarGeometry(36, ctx)
		rows := sidebarRows(nil, zhTheme(), 30, 36, ctx)
		want := Variant(actions == HistoryLess, "↑ 收起", "↓ 加载更多")
		require.That(t, strings.HasPrefix(ansi.Strip(rows[l.HistoryActionRow]), "   "+want), rows[l.HistoryActionRow])
	}
}

func TestSidebarHistoryActions(t *testing.T) {
	for _, left := range []bool{false, true} {
		for _, actions := range []HistoryAction{HistoryMore, HistoryLess, HistoryMore | HistoryLess} {
			ctx := SidebarContext{History: []string{"recent"}, HistoryActions: actions, OnLeft: left}
			for _, height := range []int{8, 36} {
				l := SidebarGeometry(height, ctx)
				require.That(t, l.HistoryActionRow == l.HistoryStart+1+Variant(height == 36, 1, 0), l)
				for _, width := range []int{1, 4, 9, 16, 32} {
					row := sidebarRows(nil, testTheme(), width, height, ctx)[l.HistoryActionRow]
					require.That(t, ansi.StringWidth(row) == width, row)
					if width == 9 && actions == HistoryMore|HistoryLess {
						_, inner := SidebarContentBounds(width, left)
						require.That(t, strings.Contains(ansi.Strip(row), "↓") && strings.Contains(ansi.Strip(row), "↑"), row)
						require.That(t, HistoryActionAt(ctx, inner, 1) == HistoryMore && HistoryActionAt(ctx, inner, inner-2) == HistoryLess, inner)
					}
					if width != 32 {
						continue
					}
					start, inner := SidebarContentBounds(width, left)
					zh := ansi.Strip(sidebarRows(nil, zhTheme(), width, height, ctx)[l.HistoryActionRow])
					var previous HistoryAction
					for x := -1; x <= inner; x++ {
						hit := HistoryActionAt(ctx, inner, x)
						require.That(t, hit == 0 || previous == 0 || previous == hit, x)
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
						focused := ctx
						focused.HistoryHover = action
						require.That(t, sidebarRows(nil, testTheme(), width, height, focused)[l.HistoryActionRow] != row, label)
						focused.HistoryBusy = true
						for x := first - 1; x <= first+ansi.StringWidth(label); x++ {
							require.That(t, HistoryActionAt(ctx, inner, x) == action && HistoryActionAt(focused, inner, x) == 0, line, x)
						}
					}
				}
			}
		}
	}
}
