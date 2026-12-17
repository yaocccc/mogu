package render

import (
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
		toolRun(items, theme, opts, 96, true, true)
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
		if want := Transcript(items, testTheme(), opts); !equalDocuments(got, want) {
			t.Fatal("cached activity rendering differs")
		}
		return got
	}
	doc := render()
	plain := ansi.Strip(doc.FullText())
	for _, want := range []string{"✓ second", "✗ third", "○ fourth"} {
		if !strings.Contains(plain, want) {
			t.Fatal("missing " + want)
		}
	}
	if strings.Contains(plain, "✓ oldest") || strings.Contains(plain, "Running") || strings.Contains(plain, "……") {
		t.Fatal("activity must be one card with only latest three calls")
	}
	require.That(t, len(doc.Blocks) == 4 && !doc.Blocks[0].Expanded, "activity must keep the group collapsed and expose three tool fold targets")
	items[3].Running = false
	items[3].HasResult = true
	require.That(t, strings.Contains(ansi.Strip(render().FullText()), "✓ fourth"), "status update missing")
	opts.Expanded = map[string]bool{"tool-group:a": false}
	require.That(t, len(render().ActivityRows) != 0, "manual collapse hid independent activity")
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

func TestLiveCallsPreviewAndExpansionAreExclusive(t *testing.T) {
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
		require.That(t, strings.Trim(rows[group.End], " │") != "", "blank line between header and calls")
		require.That(t, strings.Contains(plain, "✓ oldest") == expanded, "expanded state did not control complete call list")
		for _, label := range []string{"✓ second", "✓ third", "○ fourth"} {
			require.Thatf(t, strings.Count(plain, label) == 1, "duplicated or missing call %q: %s", label, plain)
		}
		require.That(t, !expanded || strings.Trim(rows[group.End], " │") != "…", "expanded group retained omission row")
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
			opts := Options{Width: 100, ShowToolActivity: true, Expanded: map[string]bool{"tool-group:old": groupOpen}}
			doc := Transcript(items, testTheme(), opts)
			require.Thatf(t, blockByID(t, doc, "recent").Expanded, "%s should default open (group open=%v)", name, groupOpen)
			require.Thatf(t, !groupOpen || !blockByID(t, doc, "old").Expanded, "older %s should not default open", name)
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
		opts.Expanded = map[string]bool{"tool-group:0": true, "0": false, "1": true, "2": false, "3": true, "4": true, "5": false}
		require.That(t, equalDocuments(got, Transcript(items, testTheme(), opts)), "activity changed child folds")
	}
}

func TestToolActivityUsesAvailableWidth(t *testing.T) {
	for _, name := range []string{"edit", "write", "read"} {
		item := view.Item{ID: "tool", Role: "tool", ToolName: name, Running: true}
		for _, width := range []int{1, 20, 80, 120, 180} {
			opts := Options{ExpandTools: true, Expanded: map[string]bool{item.ID: true}}
			rows, _ := toolRun([]view.Item{item}, testTheme(), opts, width, true, false)
			indent := min(2, width-1)
			want, _ := toolLayout(item, testTheme(), opts, width-indent)
			require.Thatf(t, len(rows) == len(want), "%s at width %d: different layout height", name, width)
			for i := range rows {
				require.Thatf(t, rows[i] == strings.Repeat(" ", indent)+want[i], "%s at width %d: row %d differs from full-width layout", name, width, i)
			}
		}
	}
}

func TestToolActivityOmissionRow(t *testing.T) {
	for _, count := range []int{1, 3, 4, 10} {
		items := make([]view.Item, count)
		for i := range items {
			items[i] = view.Item{Role: "tool", ToolName: "read"}
		}
		rows, _ := toolRun(items, testTheme(), Options{}, 80, true, false)
		require.That(t, !strings.ContainsAny(ansi.Strip(strings.Join(rows, "\n")), "╭╮╰╯│─"), "activity must not have a card border")
		first := strings.Trim(ansi.Strip(rows[0]), " │")
		require.Thatf(t, (first == "…") == (count > 3), "count %d: first row %q", count, first)
		want := min(count, 3)
		if count > 3 {
			want++
		}
		require.Thatf(t, len(rows) == want, "count %d: got %d rows, want %d", count, len(rows), want)
	}
}

func TestToolActivityNarrowGeometry(t *testing.T) {
	items := []view.Item{{ID: "t", Role: "tool", ToolName: "工具", Text: strings.Repeat("界👩‍💻", 30), Running: true}}
	for _, width := range []int{1, 2, 4, 8, 12, 20, 80, 160} {
		doc := Transcript(items, testTheme(), Options{Width: width, ShowToolActivity: true})
		checkWidth(t, doc.FullText(), width)
	}
}
