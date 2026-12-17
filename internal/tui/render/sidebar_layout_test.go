package render

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestSidebarViewportRows(t *testing.T) {
	sessions := []SessionRow{{ID: "1", Name: "Tab", Project: "agent"}}
	ctx := SidebarContext{OnLeft: true, ProjectCwd: "/project", OpenCount: 1, History: []string{"Old"}}
	for mode := 0; mode < 4; mode++ {
		switch mode {
		case 1:
			for range 12 {
				ctx.History = append(ctx.History, "Old")
			}
		case 2:
			ctx.OnLeft = false
		case 3:
			ctx.Plugins = []view.PluginCard{{Title: "Pinned", Text: "首行\n" + strings.Repeat("宽", 30)}}
		}
		for h := 1; h <= 60; h++ {
			l := SidebarGeometry(h, ctx)
			if len(ctx.Plugins) > 0 {
				base := ctx
				base.Plugins = nil
				before := SidebarGeometry(h, base)
				require.That(t, l.UsageRow == before.UsageRow && l.OpenCount == before.OpenCount, l)
				if l.PluginCount > 0 {
					require.That(t, l.PluginCount >= 2 && l.PluginStart+l.PluginCount == l.UsageRow-1 && l.OpenStart+l.OpenCount*SidebarSessionRows <= l.PluginRow, l)
				}
			}
			for _, w := range []int{1, 6, 12, 24, 36} {
				rows := strings.Split(ansi.Strip(Sidebar(sessions, testTheme(), w, h, ctx)), "\n")
				require.That(t, len(rows) == h, h, len(rows))
				for _, row := range rows {
					require.Thatf(t, ansi.StringWidth(row) == w, "w=%d row=%q", w, row)
				}
				if w < 24 {
					continue
				}
				check := func(row int, label string) {
					t.Helper()
					require.Thatf(t, row >= 0 && row < h && strings.Contains(rows[row], label), "%dx%d mode %d row %d want %q: %v %+v", w, h, mode, row, label, rows, l)
				}
				if l.HistoryCount > 0 {
					check(l.HistoryStart, "Old")
					check(l.HistoryStart+l.HistoryCount-1, "Old")
				}
				if l.NewRow >= 0 {
					check(l.NewRow, "+ New")
				}
				if l.OpenCount > 0 {
					check(l.OpenStart, "Tab")
					check(l.OpenStart+1, "agent")
				}
				if l.PluginCount > 0 {
					check(l.PluginStart, "Pinned")
					check(l.PluginStart+1, "首行")
					if l.PluginCount == 3 {
						check(l.PluginStart+2, "…")
					}
				}
			}
		}
	}
}

func BenchmarkSidebar(b *testing.B) {
	theme := zhTheme()
	ctx := SidebarContext{ProjectName: "mogu", ProjectCwd: "~/workspace/mogu", DaemonName: "local"}
	var tabs []SessionRow
	for range 12 {
		ctx.History = append(ctx.History, "优化 sidebar")
		tabs = append(tabs, SessionRow{ID: "1", Name: "检查布局"})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctx.Frame = i
		Sidebar(tabs, theme, 32, 40, ctx)
	}
}

func TestSidebarStartsAtProjectSelector(t *testing.T) {
	// Context usage and the Codex mode live in the editor footer, plan usage
	// on the dashboard: nothing precedes the project selector.
	ctx := SidebarContext{History: []string{"recent"}}
	layout := SidebarGeometry(40, ctx)
	rows := strings.Split(ansi.Strip(Sidebar(nil, testTheme(), 36, 40, ctx)), "\n")
	require.Thatf(t, layout.ProjectRow == 0 && strings.Contains(rows[0], "Select") && strings.Contains(rows[layout.NewRow], "+ New") && layout.NewRow == SidebarNewRow+SidebarHistoryRows, "header left a stray row: %+v %q", layout, rows[:4])
	require.That(t, strings.Trim(rows[1], " │") == "" && strings.Contains(rows[2], "recent"), "expected a blank row below the project selector")
	for _, absent := range []string{"Mode", "CTX", "Codex", "Claude", "%"} {
		require.Thatf(t, !strings.Contains(strings.Join(rows, "\n"), absent), "unexpected %s", absent)
	}
}

func TestSidebarStatsFitAtEveryHeight(t *testing.T) {
	ctx := SidebarContext{History: []string{"first", "second", "third", "fourth", "fifth"}, OpenCount: 30, OpenOffset: 22, HistoryOffset: 2}
	sessions := make([]SessionRow, 30)
	for i := range sessions {
		sessions[i] = SessionRow{ID: "1", Name: "Open session"}
	}
	for _, height := range []int{1, 2, 3, 4, 5, 6, 7, 8, 16, 24, 40, 60} {
		for _, width := range []int{8, 16, 24, 36} {
			layout := SidebarGeometry(height, ctx)
			raw := Sidebar(sessions, testTheme(), width, height, ctx)
			rows := strings.Split(ansi.Strip(raw), "\n")
			require.Thatf(t, len(rows) == height, "height %d: got %d rows", height, len(rows))
			checkWidth(t, raw, width)
			{
				require.Thatf(t, !(layout.ProjectRow != 0 || layout.HistoryCount > 0 && layout.HistoryStart+layout.HistoryCount > height || layout.NewRow >= height || layout.OpenCount > 0 && layout.OpenStart+layout.OpenCount*SidebarSessionRows > height || height >= 5 && layout.UsageRow != height-1), "navigation overflows or moved: %+v", layout)
			}
		}
	}
}

func TestSidebarDoesNotDisplayDirectoryOrModel(t *testing.T) {
	ctx := SidebarContext{History: []string{"Selected"}}
	rows := strings.Split(ansi.Strip(Sidebar(nil, testTheme(), 32, 25, ctx)), "\n")
	require.Thatf(t, !strings.Contains(strings.Join(rows, "\n"), "/very/long/"), "directory handling: %q", rows[:5])
	for _, width := range []int{1, 4, 8, 16, 28, 32, 48} {
		checkWidth(t, Sidebar(nil, testTheme(), width, 25), width)
	}
}

func TestTodoRowAnimationAndStatus(t *testing.T) {
	plan := []view.PlanStep{
		{Goal: "Running step", Status: "in_progress"},
		{Goal: "Waiting step", Status: "pending"},
		{Goal: "Finished step", Status: "completed"},
	}
	theme := testTheme()
	theme.Dim = "#667788"
	for frame := range sweepPeriod {
		wants := []string{
			paint("○", visualDim(theme)) + " " + animateTodoText("1. Running step", frame),
			paint("○", theme.Dim) + " " + paint("2. Waiting step", theme.Dim),
			paint("✓", theme.Success) + " " + paint("3. Finished step", theme.Muted),
		}
		for i, want := range wants {
			got := TodoRow(plan, theme, frame, 40, 0, len(plan), i)
			require.Thatf(t, got == want, "incorrect style for step %d: %q", i+1, got)
		}
	}
	// Show two rows, starting at the second step: numbering and the
	// scrollbar are relative to the entire plan, not the visible slice.
	for _, width := range []int{8, 14, 36} {
		for row := range 2 {
			got := TodoRow(plan, theme, 0, width, 1, 2, row)
			require.That(t, ansi.StringWidth(got) == width && strings.Contains(ansi.Strip(got), strconv.Itoa(row+2)+"."), got)
		}
	}
}

func TestTodoTitleShowsCurrentStep(t *testing.T) {
	theme := testTheme()
	step := func(goal, status string) view.PlanStep { return view.PlanStep{Goal: goal, Status: status} }
	for _, c := range []struct {
		plan  []view.PlanStep
		width int
		want  string
	}{
		{[]view.PlanStep{step("a", "completed"), step("b", "pending")}, 40, "› 1/2"},
		{[]view.PlanStep{step("a", "completed"), step("b", "completed")}, 40, "› 2/2 ✓"},
		// The last step running reads n/n but is not the completed summary.
		{[]view.PlanStep{step("a", "completed"), step("b", "completed"), step("c", "completed"), step("同步双语文档", "in_progress")}, 40, "› 4/4 同步双语文档"},
		{[]view.PlanStep{step("移除web和tui的位置", "in_progress"), step("b", "pending"), step("c", "pending")}, 40, "› 1/3 移除web和tui的位置"},
		// Out of order: the running step's place, not completed+1.
		{[]view.PlanStep{step("a", "completed"), step("b", "pending"), step("c", "completed"), step("cur", "in_progress"), step("e", "completed")}, 40, "› 4/5 cur"},
		{[]view.PlanStep{step("next", "pending"), step("first", "in_progress"), step("second", "in_progress")}, 40, "› 2/3 first"},
		// A blank running goal keeps its position and adds no text.
		{[]view.PlanStep{step("a", "completed"), step(" \n", "in_progress"), step("second", "in_progress")}, 40, "› 2/3"},
		{[]view.PlanStep{step("\x1b]0;bad\a运行\n中\x01", "in_progress")}, 40, "› 1/1 运行 中"},
		{[]view.PlanStep{step(strings.Repeat("宽", 20), "in_progress")}, 16, "› 1/1 宽宽宽宽…"},
	} {
		got := TodoTitle(c.plan, theme, c.width, false)
		require.That(t, ansi.Strip(got) == c.want && ansi.StringWidth(got) <= c.width, got, c.want)
		require.That(t, !strings.Contains(ansi.Strip(got), "·"), got)
		if TodoComplete(c.plan) {
			require.That(t, strings.HasSuffix(got, paint("✓", theme.Success)))
		} else {
			require.That(t, strings.HasPrefix(got, paint("›", visualDim(theme))+" "))
		}
	}
	// Expanded: a down arrow and the progress only, never the goal; the last
	// step running stays a running title rather than the completed summary.
	for _, c := range []struct {
		plan []view.PlanStep
		want string
	}{
		{[]view.PlanStep{step("移除web和tui的位置", "in_progress"), step("b", "pending"), step("c", "pending")}, "⌄ 1/3"},
		{[]view.PlanStep{step("a", "completed"), step("b", "pending"), step("c", "completed"), step("cur", "in_progress"), step("e", "completed")}, "⌄ 4/5"},
		{[]view.PlanStep{step("a", "completed"), step("b", "completed"), step("c", "in_progress")}, "⌄ 3/3"},
		{[]view.PlanStep{step("a", "completed"), step("b", "completed")}, "⌄ 2/2"},
	} {
		got := TodoTitle(c.plan, theme, 40, true)
		require.That(t, ansi.Strip(got) == c.want, got, c.want)
		require.That(t, strings.HasPrefix(got, paint("⌄", visualDim(theme))+" "))
	}
	require.That(t, TodoTitle(nil, theme, 40, false) == "")
}

func TestTodoSweepMatchesWorkingParameters(t *testing.T) {
	require.That(t, sweepPeriod == 26 && sweepActive == 19, "todo must share the working message's 26-frame period")
	colors := regexp.MustCompile(`\x1b\[38;2;(\d+);\d+;\d+m`)
	for _, width := range []int{1, 12, 40, 100} {
		content := strings.Repeat("x", width)
		for frame := 0; frame < 2*sweepPeriod; frame++ {
			// Same phase, travel, sigma, strength and cutoff as animateForeground.
			phase := frame % 26
			center := float64(phase*(width+2)/18 - 1)
			for col, rgb := range colors.FindAllStringSubmatch(animateTodoText(content, frame), -1) {
				want := 136
				if phase < 19 {
					distance := (float64(col) - center) / 2.0
					blend := math.Exp(-0.5*distance*distance) * 0.9
					if blend > 0.01 {
						want = int(math.Round(136 + (190-136)*blend))
					}
				}
				level, _ := strconv.Atoi(rgb[1])
				require.Thatf(t, level == want, "working sweep mismatch: width=%d frame=%d column=%d got=%d want=%d", width, frame, col, level, want)
			}
		}
	}
	// The entering highlight begins at the number; the caller excludes the icon.
	prefix := colors.FindAllStringSubmatch(animateTodoText("1. Running step", 2), -1)
	level, _ := strconv.Atoi(prefix[0][1])
	require.That(t, level > 136, "number must participate in the sweep")
}

func TestTodoTextNeutralSweep(t *testing.T) {
	colors := regexp.MustCompile(`\x1b\[38;2;(\d+);(\d+);(\d+)m`)
	for _, content := range []string{"", "3. 检查 👩‍💻 é", "12. Verify changes"} {
		previous := ""
		changed := false
		for frame := 0; frame < sweepPeriod; frame++ {
			got := animateTodoText(content, frame)
			require.That(t, ansi.Strip(got) == content && ansi.StringWidth(got) == ansi.StringWidth(content), "animation changed text or width")
			require.That(t, got == animateTodoText(content, frame+sweepPeriod), "sweep must repeat at its configured period")
			for _, rgb := range colors.FindAllStringSubmatch(got, -1) {
				level, _ := strconv.Atoi(rgb[1])
				require.Thatf(t, rgb[1] == rgb[2] && rgb[2] == rgb[3] && level >= 136 && level <= 190, "expected neutral gray to soft white: %v", rgb)
				require.That(t, frame < sweepActive || level == 136, "pause should return to neutral gray")
			}
			if frame > 0 && got != previous {
				changed = true
			}
			previous = got
		}
		require.That(t, content == "" || changed, "text must animate")
	}
}
