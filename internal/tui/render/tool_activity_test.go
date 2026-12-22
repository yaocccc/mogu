package render

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func BenchmarkToolActivityFolds(b *testing.B) {
	items := make([]view.Item, 64)
	for i := range items {
		items[i] = view.Item{ID: fmt.Sprint(i), Role: "tool", ToolName: "write", Text: "done"}
	}
	theme, opts := testTheme(), Options{Expanded: map[string]bool{}}
	for i := range 512 {
		opts.Expanded[fmt.Sprintf("history-%d", i)] = i%2 == 0
	}
	b.ReportAllocs()
	for b.Loop() {
		toolRun(items, theme, opts, 96, true)
	}
}

func TestToolActivityCardLifecycleAndCache(t *testing.T) {
	items := []view.Item{
		{ID: "a", Role: "tool", ToolName: "oldest", HasResult: true, Text: "old result"},
		{ID: "b", Role: "tool", ToolName: "second", HasResult: true, Text: "short summary"},
		{ID: "c", Role: "tool", ToolName: "third", HasResult: true, Error: true, Text: "failed summary"},
		{ID: "d", Role: "tool", ToolName: "fourth", Running: true},
	}
	opts := Options{Width: 100, ShowToolActivity: true}
	var cache TranscriptCache
	render := func() Document {
		t.Helper()
		got := cache.Transcript(items, testTheme(), opts)
		want := Transcript(items, testTheme(), opts)
		require.That(t, equalDocuments(got, want), "cached activity rendering differs")
		return got
	}
	doc := render()
	plain := ansi.Strip(doc.FullText())
	mustHave(t, plain, "✓ oldest", "✓ second", "✗ third", "○ fourth")
	require.That(t, !strings.Contains(plain, "Running") && !strings.Contains(plain, "earlier"), "four calls should fit without an earlier row")
	require.That(t, len(doc.Blocks) == 5 && doc.Blocks[0].Expanded, "the live group must report its actual open state")
	items[3].Running = false
	items[3].HasResult = true
	require.That(t, strings.Contains(ansi.Strip(render().FullText()), "✓ fourth"), "status update missing")
	opts.Expanded = map[string]bool{"tool-group:a": false}
	doc = render()
	require.That(t, len(doc.ActivityRows) == 1 && len(doc.Blocks) == 1 && !doc.Blocks[0].Expanded, "folded group should keep only the active header")
	opts.Expanded["tool-group:a"] = true
	require.That(t, len(render().ActivityRows) != 0, "explicit expansion hid independent activity")
	opts.Expanded = nil
	opts.ExpandTools = true
	require.That(t, len(render().ActivityRows) != 0, "global expansion hid independent activity")
	opts.ExpandTools = false
	opts.ShowToolActivity = false
	require.That(t, len(render().ActivityRows) <= 0, "saved history showed live activity")
	opts.ShowToolActivity = true
	items = append(items, view.Item{ID: "thought", Role: "thinking", Text: "thinking"})
	opts.ShowThinking = true
	require.That(t, len(render().ActivityRows) != 0, "thinking ended activity before prose")
	items = append(items, view.Item{ID: "reply", Role: "assistant", Text: "Here is the explanation"})
	require.That(t, len(render().ActivityRows) <= 0, "prose did not end activity")
	items = append(items, view.Item{ID: "e", Role: "tool", ToolName: "newcall", Running: true})
	if plain := ansi.Strip(render().FullText()); strings.Contains(plain, "Running") || !strings.Contains(plain, "○ newcall") || strings.Contains(plain, "✓ second") {
		t.Fatal("new group did not replace activity")
	}
	// A later section must also invalidate the prior section's activity cache.
	items = append(items, view.Item{ID: "u", Role: "user", Text: "new request"})
	require.That(t, len(render().ActivityRows) <= 0, "new user message left stale activity")
}

func TestLiveGroupHonorsExplicitFold(t *testing.T) {
	items := []view.Item{
		{ID: "a", Role: "tool", ToolName: "oldest", HasResult: true},
		{ID: "b", Role: "tool", ToolName: "second", HasResult: true},
		{ID: "c", Role: "tool", ToolName: "third", HasResult: true},
		{ID: "d", Role: "tool", ToolName: "fourth", Running: true},
	}
	for _, expanded := range []bool{false, true} {
		opts := Options{Width: 100, ShowToolActivity: true, Expanded: map[string]bool{"tool-group:a": expanded}}
		doc := Transcript(items, testTheme(), opts)
		plain := ansi.Strip(doc.FullText())
		rows := strings.Split(plain, "\n")
		group := blockByID(t, doc, "tool-group:a")
		require.That(t, group.Expanded == expanded)
		if !expanded {
			require.That(t, len(doc.Blocks) == 1 && !strings.Contains(plain, "✓") && !strings.Contains(plain, "○ fourth"), plain)
			continue
		}
		require.That(t, strings.Trim(rows[group.End], " │") != "", "blank line between header and calls")
		for _, label := range []string{"✓ oldest", "✓ second", "✓ third", "○ fourth"} {
			require.Thatf(t, strings.Count(plain, label) == 1, "duplicated or missing call %q: %s", label, plain)
		}
	}
}

func TestToolActivityDefaultsFileChangesOpen(t *testing.T) {
	for _, name := range []string{"write", "edit"} {
		for _, groupOpen := range []bool{false, true} {
			items := []view.Item{
				{ID: "old", Role: "tool", ToolName: name},
				{ID: "read", Role: "tool", ToolName: "read"},
				{ID: "bash", Role: "tool", ToolName: "bash"},
				{ID: "recent", Role: "tool", ToolName: name, Running: true},
			}
			opts := Options{Width: 100, ShowToolActivity: true, Expanded: map[string]bool{}}
			if groupOpen {
				opts.Expanded["tool-group:old"] = true
			}
			doc := Transcript(items, testTheme(), opts)
			require.Thatf(t, blockByID(t, doc, "recent").Expanded, "%s should default open (group open=%v)", name, groupOpen)
			require.Thatf(t, !blockByID(t, doc, "old").Expanded, "older %s should not default open", name)
			require.That(t, !blockByID(t, doc, "read").Expanded && !blockByID(t, doc, "bash").Expanded, "unrelated tools should remain collapsed")
			opts.Expanded["recent"] = false
			require.Thatf(t, !blockByID(t, Transcript(items, testTheme(), opts), "recent").Expanded, "%s ignored manual collapse", name)
			delete(opts.Expanded, "recent")
			opts.ShowToolActivity = false
			opts.Expanded["tool-group:old"] = true
			items[3].Running = false
			require.Thatf(t, !blockByID(t, Transcript(items, testTheme(), opts), "recent").Expanded, "%s remained auto-expanded after activity ended", name)
		}
	}
}

func TestExpandedActivityMatchesExplicitChildFolds(t *testing.T) {
	items := make([]view.Item, 6)
	for i := range items {
		items[i] = view.Item{ID: fmt.Sprint(i), Role: "tool", ToolName: "edit", Text: "result"}
	}
	for _, all := range []bool{false, true} {
		opts := Options{Width: 96, ExpandTools: all, ShowToolActivity: true,
			Expanded: map[string]bool{"tool-group:0": true, "1": true, "5": false}}
		got := Transcript(items, testTheme(), opts)
		require.That(t, len(opts.Expanded) == 3, "activity changed shared overrides")
		opts.Expanded = map[string]bool{"tool-group:0": true, "1": true, "2": all, "3": all, "4": all, "5": false}
		require.That(t, equalDocuments(got, Transcript(items, testTheme(), opts)), "activity changed child folds")
	}
}

func TestToolActivityUsesAvailableWidth(t *testing.T) {
	for _, name := range []string{"edit", "write", "read"} {
		item := view.Item{ID: "tool", Role: "tool", ToolName: name, Running: true}
		for _, width := range []int{1, 20, 80, 120, 180} {
			opts := Options{ExpandTools: true, Expanded: map[string]bool{item.ID: true}}
			rows, _ := toolRun([]view.Item{item}, testTheme(), opts, width, true)
			indent := min(2, width-1)
			want, _ := toolLayout(item, testTheme(), opts, width-indent)
			require.Thatf(t, len(rows) == len(want), "%s at width %d: different layout height", name, width)
			for i := range rows {
				require.Thatf(t, rows[i] == strings.Repeat(" ", indent)+want[i], "%s at width %d: row %d differs from full-width layout", name, width, i)
			}
		}
	}
}

func TestEarlierCallsToggleAndPins(t *testing.T) {
	items := make([]view.Item, 11)
	for i := range items {
		items[i] = view.Item{ID: fmt.Sprintf("t%d", i), Role: "tool", ToolName: fmt.Sprintf("read%d", i), HasResult: true}
	}
	items[0].Error, items[1].Running = true, true
	folds := map[string]bool{}
	opts := Options{Width: 80, Expanded: folds, ShowToolActivity: true}
	var cache TranscriptCache
	check := func(count int, all bool) Document {
		t.Helper()
		doc := cache.Transcript(items, testTheme(), opts)
		require.That(t, equalDocuments(doc, Transcript(items, testTheme(), opts)), "cache disagrees with full layout")
		b := blockByID(t, doc, "tool-earlier:t0")
		want := fmt.Sprintf("%d earlier calls %s", count, Variant(all, "Hide", "Show"))
		require.That(t, b.Foldable && b.Expanded == all && b.End == b.Start+1 && b.Start == blockByID(t, doc, "tool-group:t0").End && b.End == blockByID(t, doc, "t0").Start, b)
		require.That(t, strings.Contains(ansi.Strip(doc.Line(b.Start)), want), doc.FullText())
		return doc
	}
	doc := check(5, false)
	require.That(t, len(doc.Blocks) == 8 && doc.Blocks[1].ID == "tool-earlier:t0" && doc.Blocks[2].ID == "t0" && doc.Blocks[3].ID == "t1" && doc.Blocks[4].ID == "t7", doc.Blocks)
	folds["t2"] = true
	require.That(t, blockByID(t, check(4, false), "t2").Expanded, "pinned tool hidden")
	folds["tool-earlier:t0"] = true
	require.That(t, len(check(4, true).Blocks) == 13, "earlier tools missing")
	folds["tool-earlier:t0"] = false
	require.That(t, len(check(4, false).Blocks) == 9)
	delete(folds, "t2")
	check(5, false)
	opts.ExpandTools = true
	delete(folds, "tool-earlier:t0")
	require.That(t, blockByID(t, check(5, true), "t3").Expanded, "global expand did not reveal earlier results")
	opts.ExpandTools = false
	items = items[:7]
	doc = cache.Transcript(items, testTheme(), opts)
	require.That(t, strings.Contains(ansi.Strip(doc.FullText()), "1 earlier call Show"), doc.FullText())
	for _, width := range []int{1, 2, 7, 16, 20, 40} {
		opts.Width = width
		checkWidth(t, cache.Transcript(items, zhTheme(), opts).FullText(), width)
	}
}

func TestOnlyLastToolUsesAutomaticExpansion(t *testing.T) {
	items := []view.Item{
		{ID: "write", Role: "tool", ToolName: "write"},
		{ID: "edit", Role: "tool", ToolName: "edit"},
		displayFixture(),
		{ID: "read", Role: "tool", ToolName: "read"},
	}
	opts := Options{Width: 90, ShowToolActivity: true, displaySecond: 11}
	var cache TranscriptCache
	for n := 1; n <= len(items); n++ {
		doc := cache.Transcript(items[:n], testTheme(), opts)
		for i, it := range items[:n] {
			want := i == n-1 && it.ID != "read"
			require.Thatf(t, blockByID(t, doc, it.ID).Expanded == want, "after %d calls: %s", n, doc.FullText())
		}
	}
	// A card's own default cannot expand an older call when browsing history.
	opts.ShowToolActivity = false
	opts.Expanded = map[string]bool{"tool-group:write": true}
	require.That(t, !blockByID(t, cache.Transcript(items, testTheme(), opts), "abc").Expanded)
	opts.Expanded["abc"] = true
	require.That(t, blockByID(t, cache.Transcript(items, testTheme(), opts), "abc").Expanded)
}

func TestToolActivityNarrowGeometry(t *testing.T) {
	items := []view.Item{{ID: "t", Role: "tool", ToolName: "工具", Text: strings.Repeat("界👩‍💻", 30), Running: true}}
	for _, width := range []int{1, 2, 4, 8, 12, 20, 80, 160} {
		doc := Transcript(items, testTheme(), Options{Width: width, ShowToolActivity: true})
		checkWidth(t, doc.FullText(), width)
	}
}

func TestToolHeadersUseFoldingPaletteAndTokenThresholds(t *testing.T) {
	theme := testTheme()
	theme.Dim = "#666666"
	item := view.Item{ID: "t", Role: "tool", ToolName: "read", HasResult: true, Arguments: json.RawMessage(`{"path":"sample.ts","offset":7}`), Text: "export const answer = 42;", EstimatedTokens: 5000}
	row := toolCallHeader(item, false, theme, 100)
	require.That(t, ansi.StringWidth(row) < 100 && !strings.Contains(ansi.Strip(row), "  ≈"), "short tool header padded to full width")
	mustHave(t, row, paint("✓", theme.Success), paint("read", theme.Text), paint(toolPreview(item), theme.Dim), paint("≈5.0k tok", "#ffa500"))
	require.That(t, !strings.Contains(ansi.Strip(row), `"path":`), "protocol parameters leaked into header")
	for _, tc := range []struct {
		n            int
		label, color string
	}{{4999, "≈5.0k tok", theme.Dim}, {5000, "≈5.0k tok", "#ffa500"}, {9999, "≈10.0k tok", "#ffa500"}, {10000, "≈10.0k tok", theme.Error}, {1_000_000, "≈1.0M tok", theme.Error}} {
		got := tokenBadge(tc.n, theme)
		require.Thatf(t, got == paint(tc.label, tc.color), "token threshold %d: %q", tc.n, got)
	}
	failed := item
	failed.Error = true
	failed.EstimatedTokens = 7000
	group := toolGroupHeader([]view.Item{item, failed}, true, theme, 100)
	mustHave(t, group, "2 calls", "2read", "1❌", "≈12.0k", paint(" 1❌", theme.Error))
	long := item
	long.Arguments = json.RawMessage(`{"path":"` + strings.Repeat("long-path/", 30) + `"}`)
	got := toolCallHeader(long, false, theme, 200)
	require.That(t, ansi.StringWidth(got) <= 80, "tool summary exceeds 80 columns")
	for width := 1; width <= 132; width++ {
		checkWidth(t, toolCallHeader(item, true, theme, width), width)
		checkWidth(t, toolGroupHeader([]view.Item{item, failed}, false, theme, width), width)
	}
}
func TestCompactToolGroupSummary(t *testing.T) {
	items := []view.Item{
		{ToolName: "edit", HasResult: true, EstimatedTokens: 5000},
		{ToolName: "edit", HasResult: true, EstimatedTokens: 5000},
		{ToolName: "bash", HasResult: true, Error: true, EstimatedTokens: 1200},
	}
	got := ansi.Strip(toolGroupHeader(items, false, testTheme(), 120))
	require.That(t, got == "› 3 calls · 2edit  1bash 1❌ ≈11.2k", got)
	items[0].Running = true
	items[1].HasResult = false
	got = ansi.Strip(toolGroupHeader(items, false, testTheme(), 120))
	require.That(t, !strings.Contains(got, "✓") && strings.Contains(got, "1❌"), "unexpected outcome counts: "+got)
	items[2].Error = false
	got = ansi.Strip(toolGroupHeader(items, false, testTheme(), 120))
	require.That(t, got == "› 3 calls · 2edit  1bash ≈11.2k", got)
}

func TestToolGroupSpacingAroundProse(t *testing.T) {
	items := []view.Item{{ID: "before", Role: "assistant", Text: "Before"}, {ID: "a", Role: "tool", ToolName: "read", Text: "source"}, {ID: "b", Role: "tool", ToolName: "bash", Text: "result"}, {ID: "reply", Role: "assistant", Text: "Done"}}
	for _, expanded := range []bool{false, true} {
		for _, results := range []bool{false, true} {
			opts := Options{Width: 80, Expanded: map[string]bool{"tool-group:a": expanded, "a": results, "b": results}}
			doc := Transcript(items, testTheme(), opts)
			group := blockByID(t, doc, "tool-group:a")
			before := blockByID(t, doc, "before")
			reply := blockByID(t, doc, "reply")
			rows := strings.Split(ansi.Strip(doc.FullText()), "\n")
			require.That(t, group.End == group.Start+1 && group.Start == before.End+1 && strings.Trim(rows[before.End], " │") == "", "prose → group must have one blank row, with a one-row header hit range")
			end := group.End
			if expanded {
				first := blockByID(t, doc, "a")
				last := blockByID(t, doc, "b")
				require.That(t, first.Start == group.End && strings.Trim(rows[group.End], " │") != "", "group header → first child must be adjacent")
				end = last.End
			}
			require.That(t, reply.Start == end+1 && strings.Trim(rows[end], " │") == "", "whole group → prose must have exactly one blank row")
			tail := Transcript(items[:3], testTheme(), opts)
			tailRows := strings.Split(ansi.Strip(tail.FullText()), "\n")
			require.That(t, strings.Trim(tailRows[len(tailRows)-2], " │") != "", "group without following prose must not leave a blank row")
		}
	}
}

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
		require.That(t, strings.HasPrefix(ansi.Strip(first), arrow+" ○ 1 calls") && strings.HasPrefix(ansi.Strip(second), arrow+" ○ 1 calls"), "active header lost its fold direction")
		require.That(t, ansi.StringWidth(first) == ansi.StringWidth(row) && ansi.StringWidth(second) == ansi.StringWidth(row), "spinner changed layout")
		require.That(t, strings.Contains(first, paint("○", visualDim(testTheme()))) && strings.Contains(second, paint("○", visualDim(testTheme()))), "marker must retain running tool color")
		idle := ansi.Strip(toolGroupHeader(items, expanded, testTheme(), 80))
		require.That(t, strings.HasPrefix(idle, arrow+" 1 calls"), "idle group retained spinner")
	}
}

func TestWorkingSweepReversesRecents(t *testing.T) {
	theme := testTheme()
	theme.Text, theme.Muted = "#c8c8cc", "#999ea3" // transcript palette
	colors := sessionPalette(theme)
	const text = "运行中 👩‍💻 · ↑35k ↓1k · 28s"
	for frame := range 27 {
		row := AnimateWorkingLine(text, frame)
		require.That(t, ansi.Strip(row) == text, "working sweep changed text")
		want := strings.NewReplacer(workbenchMuted, workbenchText, workbenchText, workbenchMuted).Replace(colors.workingTitle(text, frame))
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
