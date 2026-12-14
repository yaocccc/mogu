package render

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestRunningHeadingGradientMovesWithoutLayoutChanges(t *testing.T) {
	theme := testTheme()
	row := paint("│", theme.Border) + " › 3 calls " + paint("│", theme.Border)
	first := AnimateToolActivity(row, theme, 0)
	next := AnimateToolActivity(row, theme, 3)
	require.That(t, first != next, "heading gradient does not move")
	for _, value := range []string{first, next} {
		require.That(t, ansi.Strip(value) == ansi.Strip(row) && ansi.StringWidth(value) == ansi.StringWidth(row), "animation changed text or geometry")
		require.That(t, !strings.Contains(value, "[48;") && !strings.Contains(value, "[0m"), "animation changed background or reset styles")
	}
	require.That(t, AnimateToolActivity("Run…", theme, 2) == "Run…", "clipped heading changed")
}

func activityTestColors(row string) [][3]int {
	var result [][3]int
	var color [3]int
	var state byte
	for len(row) > 0 {
		seq, width, n, next := ansi.DecodeSequence(row, state, nil)
		state, row = next, row[n:]
		if width == 0 {
			var r, g, b int
			if count, _ := fmt.Sscanf(seq, "\x1b[38;2;%d;%d;%dm", &r, &g, &b); count == 3 {
				color = [3]int{r, g, b}
			}
		} else {
			for range width {
				result = append(result, color)
			}
		}
	}
	return result
}

func TestRunningHighlightPreservesBaseColorsAndIncludesSuffix(t *testing.T) {
	theme := testTheme()
	row := paint("› 3 calls", theme.Text) + paint(" · 2edit 1bash", theme.Muted) + paint(" 1❌", theme.Error) + paint(" ≈11.2k", theme.Warning)
	base := activityTestColors(row)
	changedTail := false
	for frame := range sweepActive {
		value := AnimateToolActivity(row, theme, frame)
		require.That(t, ansi.Strip(value) == ansi.Strip(row), "animation changed text")
		colors := activityTestColors(value)
		require.That(t, len(colors) == len(base), "animation changed geometry")
		for i, c := range colors {
			for channel := range c {
				require.That(t, c[channel] >= base[i][channel], "animation dimmed original foreground")
			}
			if i >= 9 && c != base[i] {
				changedTail = true
			}
		}
	}
	require.That(t, changedTail, "tool counts, failures and token suffix never highlighted")
	for frame := sweepActive; frame < sweepPeriod; frame++ {
		require.That(t, AnimateToolActivity(row, theme, frame) == row, "pause must preserve original ANSI colors exactly")
	}
}

func TestActiveCallsMarkerUsesToolRunningColor(t *testing.T) {
	items := []view.Item{{ID: "t", Role: "tool", ToolName: "read", Running: true}}
	for _, expanded := range []bool{false, true} {
		row := toolGroupHeader(items, expanded, testTheme(), 80, true)
		first := AnimateToolActivity(row, testTheme(), 1)
		second := AnimateToolActivity(row, testTheme(), 2)
		arrow := "›"
		if expanded {
			arrow = "⌄"
		}
		if !strings.HasPrefix(ansi.Strip(first), "○ 1 calls") || !strings.HasPrefix(ansi.Strip(second), "○ 1 calls") {
			t.Fatal("running marker did not replace fold arrow")
		}
		require.That(t, ansi.StringWidth(first) == ansi.StringWidth(row) && ansi.StringWidth(second) == ansi.StringWidth(row), "spinner changed layout")
		if !strings.Contains(first, paint("○", visualDim(testTheme()))) || !strings.Contains(second, paint("○", visualDim(testTheme()))) {
			t.Fatal("marker must retain running tool color")
		}
		idle := ansi.Strip(toolGroupHeader(items, expanded, testTheme(), 80))
		require.That(t, strings.HasPrefix(idle, arrow+" 1 calls"), "idle group retained spinner")
	}
}

func TestWorkingSweepReversesRecents(t *testing.T) {
	const text = "运行中 👩‍💻 · ↑35k ↓1k · 28s"
	for frame := range 27 {
		row := AnimateWorkingLine(text, frame)
		require.That(t, ansi.Strip(row) == text, "working sweep changed text")
		want := strings.NewReplacer(workbenchMuted, workbenchText, workbenchText, workbenchMuted).Replace(workingTitle(text, frame))
		require.Thatf(t, row == want, "working sweep did not reverse RECENTS colors at frame %d", frame)
	}
}

func TestRunningToolCallMarkerUsesDim(t *testing.T) {
	theme := testTheme()
	theme.Dim = "#667788"
	item := view.Item{ToolName: "read", Running: true}
	for _, expanded := range []bool{false, true} {
		row := toolCallHeader(item, expanded, theme, 80)
		require.That(t, strings.Contains(row, paint("○", theme.Dim)), row)
	}
	item.Error = true
	row := toolCallHeader(item, false, theme, 80)
	require.That(t, strings.Contains(row, paint("✗", theme.Error)), row)
}

func TestActivityHeadingRowsMatchCachedAndUncachedLayout(t *testing.T) {
	items := []view.Item{{ID: "u", Role: "user", Text: "start"}, {ID: "a", Role: "assistant", Text: "Checking"}, {ID: "t", Role: "tool", ToolName: "read", Running: true}}
	for _, width := range []int{20, 80} {
		opts := Options{Width: width, ShowToolActivity: true}
		var cache TranscriptCache
		for _, doc := range []Document{Transcript(items, testTheme(), opts), cache.Transcript(items, testTheme(), opts)} {
			require.Thatf(t, len(doc.ActivityRows) == 1, "missing heading metadata: %+v", doc.ActivityRows)
			rows := strings.Split(doc.FullText(), "\n")
			require.That(t, strings.Contains(ansi.Strip(rows[doc.ActivityRows[0]]), "○ 1 calls"), "heading metadata points to wrong row")
		}
	}
}
