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

func TestTodoRowAnimationAndStatus(t *testing.T) {
	plan := []view.PlanStep{
		{Goal: "Running step", Status: "in_progress"},
		{Goal: "Waiting step", Status: "pending"},
		{Goal: "Finished step", Status: "completed"},
	}
	theme := testTheme()
	theme.Dim = "#667788"
	for frame := range todoSweepPeriod {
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
		{[]view.PlanStep{step("a", "completed"), step("b", "pending")}, 40, "› TODOS 1/2"},
		{[]view.PlanStep{step("a", "completed"), step("b", "completed")}, 40, "✓ 2/2 All done"},
		// The last step running reads n/n but is not the completed summary.
		{[]view.PlanStep{step("a", "completed"), step("b", "completed"), step("c", "completed"), step("同步双语文档", "in_progress")}, 40, "› TODOS 4/4 同步双语文档"},
		{[]view.PlanStep{step("移除web和tui的位置", "in_progress"), step("b", "pending"), step("c", "pending")}, 40, "› TODOS 1/3 移除web和tui的位置"},
		// Out of order: the running step's place, not completed+1.
		{[]view.PlanStep{step("a", "completed"), step("b", "pending"), step("c", "completed"), step("cur", "in_progress"), step("e", "completed")}, 40, "› TODOS 4/5 cur"},
		{[]view.PlanStep{step("next", "pending"), step("first", "in_progress"), step("second", "in_progress")}, 40, "› TODOS 2/3 first"},
		// A blank running goal keeps its position and adds no text.
		{[]view.PlanStep{step("a", "completed"), step(" \n", "in_progress"), step("second", "in_progress")}, 40, "› TODOS 2/3"},
		{[]view.PlanStep{step("\x1b]0;bad\a运行\n中\x01", "in_progress")}, 40, "› TODOS 1/1 运行 中"},
		{[]view.PlanStep{step(strings.Repeat("宽", 20), "in_progress")}, 16, "› TODOS 1/1 宽…"},
	} {
		got := TodoTitle(c.plan, theme, c.width, false)
		require.That(t, ansi.Strip(got) == c.want && ansi.StringWidth(got) <= c.width, got, c.want)
		require.That(t, !strings.Contains(ansi.Strip(got), "·"), got)
		if TodoComplete(c.plan) {
			require.That(t, strings.HasPrefix(got, paint("✓", theme.Success)))
		} else {
			require.That(t, strings.HasPrefix(got, paint("›", visualDim(theme))+" "+paint("TODOS", theme.Accent)+" "))
		}
	}
	// Expanded: a down arrow and the progress only, never the goal; the last
	// step running stays a TODOS title rather than the completed summary.
	for _, c := range []struct {
		plan []view.PlanStep
		want string
	}{
		{[]view.PlanStep{step("移除web和tui的位置", "in_progress"), step("b", "pending"), step("c", "pending")}, "⌄ TODOS 1/3"},
		{[]view.PlanStep{step("a", "completed"), step("b", "pending"), step("c", "completed"), step("cur", "in_progress"), step("e", "completed")}, "⌄ TODOS 4/5"},
		{[]view.PlanStep{step("a", "completed"), step("b", "completed"), step("c", "in_progress")}, "⌄ TODOS 3/3"},
		{[]view.PlanStep{step("a", "completed"), step("b", "completed")}, "⌄ TODOS 2/2"},
	} {
		got := TodoTitle(c.plan, theme, 40, true)
		require.That(t, ansi.Strip(got) == c.want, got, c.want)
		require.That(t, strings.HasPrefix(got, paint("⌄", visualDim(theme))+" "+paint("TODOS", theme.Accent)+" "))
	}
	require.That(t, TodoTitle(nil, theme, 40, false) == "")
}

func TestTodoSweepMatchesWorkingParameters(t *testing.T) {
	require.That(t, todoSweepPeriod == 15, "todo must share the working message's 15-frame period")
	colors := regexp.MustCompile(`\x1b\[38;2;(\d+);\d+;\d+m`)
	for _, width := range []int{1, 12, 40, 100} {
		content := strings.Repeat("x", width)
		for frame := 0; frame < 30; frame++ {
			// Same phase, travel, sigma, strength and cutoff as animateForeground.
			phase := (frame % 15) * 20 / 15
			center := -2 + float64(width+3)*float64(phase)/16
			for col, rgb := range colors.FindAllStringSubmatch(animateTodoText(content, frame), -1) {
				want := 136
				if phase < 17 {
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
		for frame := 0; frame < todoSweepPeriod; frame++ {
			got := animateTodoText(content, frame)
			require.That(t, ansi.Strip(got) == content && ansi.StringWidth(got) == ansi.StringWidth(content), "animation changed text or width")
			require.That(t, got == animateTodoText(content, frame+todoSweepPeriod), "sweep must repeat at its configured period")
			for _, rgb := range colors.FindAllStringSubmatch(got, -1) {
				level, _ := strconv.Atoi(rgb[1])
				require.Thatf(t, rgb[1] == rgb[2] && rgb[2] == rgb[3] && level >= 136 && level <= 190, "expected neutral gray to soft white: %v", rgb)
				require.That(t, (frame%15)*20/15 < 17 || level == 136, "pause should return to neutral gray")
			}
			if frame > 0 && got != previous {
				changed = true
			}
			previous = got
		}
		require.That(t, content == "" || changed, "text must animate")
	}
}
