package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func displayFixture() view.Item {
	return view.Item{ID: "abc", Role: "toolResult", ToolName: "sample", HasResult: true, Text: "ORIGINAL", Display: &view.ToolDisplay{
		Plugin: "fixture", Expanded: true, Title: []view.PluginSpan{{Text: "Review", Bold: true, Tone: "success"}}, Badge: []view.PluginSpan{{Text: "badge", Code: true}},
		Timer: &view.DisplayTimer{StartedAt: 1000, FinishedAt: 65000},
		Blocks: []view.DisplayBlock{
			{Kind: "heading", Text: "Heading"}, {Kind: "line", Spans: []view.PluginSpan{{Text: "styled", Underline: true, Italic: true, Strike: true}}},
			{Kind: "field", Label: "Status", Spans: []view.PluginSpan{{Text: "ok", Tone: "accent"}}},
			{Kind: "text", Text: "multiline\ntext"}, {Kind: "code", Text: "a := 2"}, {Kind: "output", Text: "output"},
			{Kind: "markdown", Text: "**strong** *em* ~~gone~~ `code` [link](dest)"},
			{Kind: "section", Label: "Fold", Collapsed: true, Blocks: []view.DisplayBlock{{Kind: "text", Text: "hidden"}}},
			{Kind: "list", Omitted: 12, Rows: []view.DisplayRow{{Spans: []view.PluginSpan{{Text: "task"}}, Meta: []view.PluginSpan{{Text: "meta"}}, Timer: &view.DisplayTimer{StartedAt: 1000}, Open: &view.DisplayOpen{Kind: "subsession", Task: 73}, Blocks: []view.DisplayBlock{{Kind: "text", Text: "child"}}}}},
			{Kind: "unknown", Text: "unknown"},
		}, Detail: []view.DisplayBlock{{Kind: "text", Text: "DETAIL"}},
	}}
}

func TestDisplayDeclaredRowIntro(t *testing.T) {
	blocks := []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{
		{Collapsed: true, Spans: []view.PluginSpan{{Text: "标题Title"}}, Hint: []view.PluginSpan{{Text: "HINT"}}, Blocks: []view.DisplayBlock{{Kind: "text", Text: "BODY"}}},
		{Collapsed: true, Spans: []view.PluginSpan{{Text: "Idle"}}},
	}}}
	p := DisplayIntro(blocks, testTheme(), 11, nil)
	require.That(t, len(p.Lines) == 2 && len(p.Targets) == 1, p)
	head := ansi.Strip(p.Lines[0])
	require.That(t, head == "› 标题Title" && !strings.Contains(ansi.Strip(p.Lines[1]), "›"), head, p.Lines)
	p = DisplayIntro(blocks, testTheme(), 11, map[string]bool{p.Targets[0].ID: true})
	require.That(t, strings.Contains(ansi.Strip(strings.Join(p.Lines, "\n")), "BODY"), p)
}

func TestGenericDetailIgnoresTemplateAndRawMode(t *testing.T) {
	item := displayFixture()
	item.Display.GenericDetail = true
	item.Arguments = []byte(`{"path":"INPUT"}`)
	item.Details = []byte(`{"extra":"EXTRA"}`)
	for _, failed := range []bool{false, true} {
		item.Error = failed
		for _, raw := range []bool{false, true} {
			page := DisplayDetail(item, testTheme(), 80, nil, raw)
			require.That(t, len(page.Targets) == 0 && page.LiveSecond == 0)
			text := ansi.Strip(strings.Join(page.Lines, "\n"))
			require.That(t, strings.Contains(text, "path: INPUT") && strings.Contains(text, "ORIGINAL") && strings.Contains(text, "extra: EXTRA"), text)
			require.That(t, !strings.Contains(text, "↔") && !strings.Contains(text, "DETAIL") && !strings.Contains(text, "Heading"), text)
		}
	}
}

func TestToolDisplayCardLayout(t *testing.T) {
	item := displayFixture()
	for _, style := range []string{"", config.MessageStyle2, config.MessageStyle3, config.MessageStylePane} {
		th := testTheme()
		th.MessageStyle = style
		opts := Options{Width: 94, Expanded: map[string]bool{"tool-group:abc": true}, displaySecond: 18}
		var cache TranscriptCache
		doc := cache.Transcript([]view.Item{item}, th, opts)
		plain := ansi.Strip(doc.FullText())
		for _, s := range []string{"Review", "badge", "[fixture]", "1m4s", "Heading", "styled", "Status: ok", "multiline", "text", "a := 2", "output", "strong em gone code [link](dest)", "Fold", "task", "meta", "17s", "child", "12"} {
			require.Thatf(t, strings.Contains(plain, s), "missing %q for %s: %s", s, style, plain)
		}
		for _, s := range []string{"ORIGINAL", "DETAIL", "hidden", "unknown"} {
			require.That(t, !strings.Contains(plain, s), plain)
		}
		var fold string
		var found bool
		for _, b := range doc.Blocks {
			switch b.Role {
			case "displaySection":
				fold = b.ID
				require.That(t, b.Foldable && !b.Expanded && strings.Contains(doc.Line(b.Start), "Fold"), plain)
			case "subsession":
				found = true
				o := DisplayChild(item.Display, b.InspectorTask)
				require.That(t, b.InspectorParent == item.ID && o != nil && o.Task == 73 && strings.Contains(doc.Line(b.Start), "task"), plain)
			}
		}
		require.That(t, found && fold != "", plain)
		opts.Expanded[fold] = true
		doc = cache.Transcript([]view.Item{item}, th, opts)
		require.That(t, strings.Contains(doc.FullText(), "hidden"), doc.FullText())
		opts.Expanded[item.ID] = false
		doc = cache.Transcript([]view.Item{item}, th, opts)
		require.That(t, !strings.Contains(doc.FullText(), "hidden") && strings.Contains(doc.FullText(), "fixture"), doc.FullText())
	}
}

func TestToolDisplayFrozenKeysAndTimer(t *testing.T) {
	item := displayFixture()
	item.Freeze()
	items := []view.Item{item.LayoutSnapshot(), {Role: "user", ID: "end", Text: "tail"}}
	var doc Document
	var live LiveTranscript
	opts := Options{Width: 90, ExpandTools: true, displaySecond: 11}
	live.Update(&doc, items, testTheme(), opts, 0)
	require.That(t, doc.LiveSecond == 11 && strings.Contains(doc.FullText(), "10s"), doc.FullText())
	opts.displaySecond++
	live.Update(&doc, items, testTheme(), opts, len(items))
	require.That(t, doc.LiveSecond == 12 && strings.Contains(doc.FullText(), "11s"), doc.FullText())
	items[0].Display = &view.ToolDisplay{Plugin: "new", Title: []view.PluginSpan{{Text: "CHANGED"}}}
	live.Update(&doc, items, testTheme(), opts, 0)
	require.That(t, doc.LiveSecond == 0 && strings.Contains(doc.FullText(), "CHANGED") && !strings.Contains(doc.FullText(), "Review"), doc.FullText())
	items[0].Display = nil
	live.Update(&doc, items, testTheme(), opts, 0)
	require.That(t, strings.Contains(doc.FullText(), "ORIGINAL"), doc.FullText())
}

// Whole-second timers and flat card styles, adapted from pi-goui toolrender.
func TestToolDisplayElapsedBoundaries(t *testing.T) {
	l := displayLayout{second: 120}
	for _, tc := range []struct {
		timer view.DisplayTimer
		want  string
	}{
		{view.DisplayTimer{}, ""}, {view.DisplayTimer{StartedAt: 1000, FinishedAt: 500}, "0s"},
		{view.DisplayTimer{StartedAt: 1000, FinishedAt: 1400}, "0s"},
		{view.DisplayTimer{StartedAt: 1, FinishedAt: 1000}, "1s"},
		{view.DisplayTimer{StartedAt: 1, FinishedAt: 5000}, "5s"},
		{view.DisplayTimer{StartedAt: 1000, FinishedAt: 60500}, "1m0s"},
		{view.DisplayTimer{StartedAt: 1000, FinishedAt: 61000}, "1m0s"},
		{view.DisplayTimer{StartedAt: 1000, FinishedAt: 63300}, "1m2s"},
		{view.DisplayTimer{StartedAt: 1000, FinishedAt: 1<<63 - 1}, ""},
	} {
		require.That(t, l.timer(&tc.timer) == tc.want && l.LiveSecond == 0, tc)
	}
	require.That(t, l.timer(&view.DisplayTimer{StartedAt: 59000}) == "1m1s" && l.LiveSecond == 120, "live clock")
}

func TestToolDisplayProvenance(t *testing.T) {
	item := displayFixture()
	item.ToolName = item.Display.Plugin
	for _, expanded := range []bool{true, false} {
		item.Display.Expanded = expanded
		lines, _ := displayCard(item, testTheme(), Options{}, 80)
		plain := ansi.Strip(strings.Join(lines, "\n"))
		require.That(t, strings.Count(plain, "[fixture]") == 1 && !strings.Contains(plain, "fixture · [fixture]"), plain)
	}
}

func TestDisplayHeaderLoading(t *testing.T) {
	item := displayFixture()
	item.ToolName, item.Display.Badge = "fixture", nil
	item.Display.Blocks = []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{{
		Marker: []view.PluginSpan{{Text: "[loading]"}}, Spans: []view.PluginSpan{{Text: "first"}},
		Open: &view.DisplayOpen{Kind: "subsession", Task: 0},
	}}}}
	th := testTheme()
	th.MessageStyle = config.MessageStyle3
	// A truncated header repeats the full heading on two wrapped lines.
	for _, tc := range []struct{ width, first int }{{80, 1}, {20, 3}} {
		var doc Document
		lines, blocks := displayCard(item, th, Options{loading: loadingLayout{doc: &doc}}, tc.width)
		plain := ansi.Strip(strings.Join(lines, "\n"))
		require.That(t, !strings.Contains(plain, "[fixture]") && strings.Contains(plain, "fixture Review"), plain)
		require.That(t, blocks[1].Start == tc.first && strings.Contains(ansi.Strip(lines[tc.first]), "⠋ first"), plain)
		require.That(t, len(doc.loadingRows) == 1 && doc.loadingRows[0] == tc.first, doc.loadingRows, plain)
	}
	item.Display.Title = nil
	lines, _ := displayCard(item, th, Options{}, 80)
	require.That(t, len(lines) == 2 && strings.Contains(ansi.Strip(lines[0]), "fixture"), lines)
	item.ToolName = "other"
	lines, _ = displayCard(item, th, Options{}, 80)
	require.That(t, strings.Contains(ansi.Strip(lines[1]), "other · [fixture]"), lines)
}

func TestToolDisplayFlatCardsAndChildTargets(t *testing.T) {
	item := displayFixture()
	item.EstimatedTokens = 12300
	item.Display.Blocks = []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{
		{Spans: []view.PluginSpan{{Text: "First task"}}, Open: &view.DisplayOpen{Kind: "subsession", Task: 42}},
		{Spans: []view.PluginSpan{{Text: "Second task"}}, Open: &view.DisplayOpen{Kind: "subsession", Task: 17}},
	}}}
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2, config.MessageStyle3, config.MessageStylePane} {
		th := testTheme()
		th.MessageStyle = style
		lines, blocks := displayCard(item, th, Options{}, 80)
		plain := ansi.Strip(strings.Join(lines, "\n"))
		require.That(t, strings.Contains(plain, "≈12.3k tok") && strings.Contains(plain, "[fixture]"), plain)
		if toolGutter(th) || style == config.MessageStyle3 {
			require.That(t, strings.Count(plain, "└ ") == 1, plain)
			plain = strings.Replace(plain, "└ ", "", 1)
		}
		require.That(t, !strings.ContainsAny(plain, "╭╮╰╯─┌┐└┘├┤"), plain)
		require.That(t, len(blocks) == 3 && blocks[0].Expanded, blocks)
		for i, title := range []string{"First task", "Second task"} {
			b := blocks[i+1]
			require.That(t, b.Start+1 == b.End && strings.Contains(lines[b.Start], title) && b.InspectorTask == []string{"subsession:42", "subsession:17"}[i], b, plain)
		}
		for _, width := range []int{1, 6, 9, 14, 35, 78} {
			rows, _ := displayCard(item, th, Options{}, width)
			for _, row := range rows {
				require.Thatf(t, ansi.StringWidth(row) <= width, "%s: %q exceeds %d", style, ansi.Strip(row), width)
			}
		}
	}
}

func TestToolDisplayHostStatusAndPendingRaw(t *testing.T) {
	item := displayFixture()
	for _, tc := range []struct {
		running, failed, result bool
		want                    string
	}{
		{true, false, false, "Running"}, {false, true, true, "Failed"}, {false, false, false, "No result (interrupted)"}, {false, false, true, "Done"},
	} {
		item.Running, item.Error, item.HasResult = tc.running, tc.failed, tc.result
		for _, raw := range []bool{false, true} {
			page := DisplayDetail(item, testTheme(), 80, nil, raw)
			text := ansi.Strip(strings.Join(page.Lines, "\n"))
			require.That(t, strings.Contains(text, tc.want) && strings.Contains(text, "fixture"), text)
			require.That(t, len(page.Targets) > 0 && page.Targets[0].Role == "displayRaw", "raw toggle missing")
			require.That(t, strings.Contains(text, "ORIGINAL") == raw, text)
		}
	}
}

func TestToolDisplayChildLabelsAndStableTaskNumbers(t *testing.T) {
	item := displayFixture()
	row := view.DisplayRow{Spans: []view.PluginSpan{{Text: "Another"}}, Open: &view.DisplayOpen{Kind: "subsession", Task: 25}}
	item.Display.Detail = []view.DisplayBlock{{Kind: "section", Blocks: []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{row}}}}}
	for _, tc := range []struct{ key, title string }{{"subsession:25", "Another"}, {"subsession:73", "task"}} {
		o, title := DisplayChildTitle(item.Display, tc.key)
		require.That(t, o != nil && title == tc.title, title)
	}
	for _, key := range []string{"subsession:0", "subsession:2", "subsession:-1", "25", ""} {
		require.That(t, DisplayChild(item.Display, key) == nil, "unexpected recording: "+key)
	}
}

func TestToolDisplaySafeDetailAndRaw(t *testing.T) {
	item := displayFixture()
	item.Arguments = []byte(`{"secret":"ARG"}`)
	item.Details = []byte(`{"data":"NATIVE"}`)
	item.Display.Detail = append(item.Display.Detail, view.DisplayBlock{Kind: "line", Spans: []view.PluginSpan{{Text: "A\x1b["}, {Text: "2J\u202eB"}}}, view.DisplayBlock{Kind: "markdown", Text: "**hi** \x1b]52;c;secret\aend"})
	rows := ToolResultRows(item, testTheme(), 80)
	plain := ansi.Strip(strings.Join(rows, "\n"))
	require.That(t, strings.Contains(plain, "AB") && strings.Contains(plain, "hi end") && !strings.ContainsAny(plain, "\u202e\x07") && !strings.Contains(plain, "secret") && !strings.Contains(plain, "ORIGINAL"), plain)
	page := DisplayDetail(item, testTheme(), 80, nil, true)
	plain = ansi.Strip(strings.Join(page.Lines, "\n"))
	for _, s := range []string{"ARG", "NATIVE", "ORIGINAL"} {
		require.That(t, strings.Contains(plain, s), plain)
	}
	require.That(t, !strings.Contains(plain, "DETAIL"), plain)
	for _, width := range []int{1, 5, 14, 40} {
		for _, row := range DisplayIntro(displayFixture().Display.Blocks, testTheme(), width, nil).Lines {
			require.Thatf(t, ansi.StringWidth(row) <= width, "%q exceeds %d", row, width)
		}
	}
	item.Role = "approval"
	require.That(t, len(DisplayDetail(item, testTheme(), 80, nil, false).Lines) == 0, "approval used the view")
	doc := Transcript([]view.Item{item}, testTheme(), Options{Width: 90, ExpandTools: true})
	require.That(t, !strings.Contains(doc.FullText(), "Review"), doc.FullText())
}

func TestToolDisplayCompactChildRows(t *testing.T) {
	item := displayFixture()
	item.Display.Expanded = true
	meta := []view.PluginSpan{{Text: "✓ completed", Tone: "success"}, {Text: "  normal", Tone: "muted"}}
	long := "实现子会话紧凑布局\n并且保证非常长的中文标题在窄终端里安全省略"
	item.Display.Blocks = []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{
		{Spans: []view.PluginSpan{{Text: long, Bold: true}}, Meta: meta, Timer: &view.DisplayTimer{StartedAt: 1000, FinishedAt: 65000}, Open: &view.DisplayOpen{Kind: "subsession", Task: 3}},
		{Spans: []view.PluginSpan{{Text: "Short\x1b[2J"}}, Meta: meta, Open: &view.DisplayOpen{Kind: "subsession", Task: 4}},
		{Spans: []view.PluginSpan{{Text: "Nested"}}, Meta: meta, Open: &view.DisplayOpen{Kind: "subsession", Task: 5}, Blocks: []view.DisplayBlock{{Kind: "text", Text: "child"}}},
	}}}
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2, config.MessageStyle3, config.MessageStylePane} {
		th := testTheme()
		th.MessageStyle = style
		for _, width := range []int{1, 6, 12, 20, 32, 80} {
			lines, blocks := displayCard(item, th, Options{}, width)
			var tasks []Block
			for _, b := range blocks {
				if b.Role == "subsession" {
					tasks = append(tasks, b)
				}
			}
			for _, row := range lines {
				require.Thatf(t, ansi.StringWidth(row) <= width && !strings.Contains(row, "\x1b[2J"), "%s: %q exceeds %d", style, row, width)
			}
			if width < 20 {
				continue
			}
			// Adjacent leaf tasks own exactly one line each; nested rows keep the old layout.
			require.That(t, len(tasks) == 3, style, width, tasks)
			for i, key := range []string{"subsession:3", "subsession:4", "subsession:5"} {
				require.That(t, tasks[i].InspectorTask == key && tasks[i].InspectorParent == item.ID, tasks)
			}
			require.That(t, tasks[0].End-tasks[0].Start == 1 && tasks[1].Start == tasks[0].End && tasks[1].End-tasks[1].Start == 1, tasks)
			require.That(t, tasks[2].End-tasks[2].Start >= 2 && strings.Contains(ansi.Strip(strings.Join(lines[tasks[2].Start+1:tasks[2].End], "\n")), "child"), tasks)
			first, second := lines[tasks[0].Start], ansi.Strip(lines[tasks[1].Start])
			plain := ansi.Strip(first)
			require.That(t, strings.Contains(plain, "↗ 实现") && strings.Contains(plain, "…") && strings.Contains(plain, "✓"), style, width, plain)
			require.That(t, strings.Contains(second, "↗ Short") && strings.Contains(second, "✓") && (width < 32 || strings.Contains(second, "✓ completed")), second)
			require.That(t, strings.Contains(first, "\x1b[1") && strings.Contains(first, "38;2;164;173;129"), "bold title and success tone", first)
			if width == 80 {
				require.That(t, strings.HasSuffix(strings.TrimRight(plain, " │"), "✓ completed  normal  1m4s") && strings.Contains(second, "normal"), plain)
				// Statuses share the right edge of adjacent rows.
				require.That(t, ansi.StringWidth(strings.TrimRight(plain, " │")) == ansi.StringWidth(strings.TrimRight(second, " │")), plain, second)
			}
		}
	}
	item.Display.Detail = item.Display.Blocks
	detail := ansi.Strip(strings.Join(DisplayDetail(item, testTheme(), 80, nil, false).Lines, "\n"))
	require.That(t, strings.Contains(detail, "并且保证") && strings.Contains(detail, "1m4s"), "detail keeps full wrapped rows", detail)
}

func TestDisplayLoadingMarker(t *testing.T) {
	marker := []view.PluginSpan{{Text: "[load", Tone: "danger"}, {Text: "ing]"}}
	rows := []view.DisplayRow{
		{Marker: marker, Spans: []view.PluginSpan{{Text: "compact ⠋ [loading]"}}, Open: &view.DisplayOpen{Kind: "subsession", Task: 7}},
		{Marker: []view.PluginSpan{{Text: "[loading]"}}, Spans: []view.PluginSpan{{Text: "wrapped ⠋ [loading]\n⠋ continuation"}}},
		{Marker: []view.PluginSpan{{Text: "⠋"}}, MarkerLabel: "[loading]", Spans: []view.PluginSpan{{Text: "literal [loading] ⠋"}}},
		{Marker: []view.PluginSpan{{Text: "[loading] "}}, Spans: []view.PluginSpan{{Text: "not exact"}}},
	}
	item := displayFixture()
	item.Display.Blocks = []view.DisplayBlock{{Kind: "section", Label: "⠋ [loading]", Blocks: []view.DisplayBlock{{Kind: "list", Rows: rows}}}}
	items := []view.Item{
		{ID: "u", Role: "user", Text: "⠋ [loading]"},
		{ID: "a", Role: "assistant", Text: "before"},
		{ID: "tool", Role: "tool", ToolName: "other"},
		item,
	}
	for _, style := range []string{"", config.MessageStyle1, config.MessageStyle2, config.MessageStyle3, config.MessageStylePane} {
		th := testTheme()
		th.MessageStyle, th.Accent = style, "#123456"
		var live LiveTranscript
		var doc Document
		opts := Options{Width: 84, ExpandTools: true}
		live.Update(&doc, items, th, opts, 0)
		cached := doc.FullText()
		require.That(t, doc.HasToolAnimation() && len(doc.loadingRows) == 2 && doc.LiveSecond == 0, style, cached)
		first, second := doc.loadingRows[0], doc.loadingRows[1]
		require.That(t, second == first+1 && strings.Contains(doc.Line(second+1), "⠋ continuation"), style, cached)
		var task Block
		for _, b := range doc.Blocks {
			if b.InspectorTask == "subsession:7" {
				task = b
			}
		}
		require.That(t, task.Start == first && task.End == second, style, task)
		for i, glyph := range []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏⠋") {
			for j, line := range doc.Range(first, second+1) {
				got := doc.AnimateToolRow(first+j, line, th, i)
				label := []string{"compact", "wrapped"}[j]
				require.That(t, strings.Contains(ansi.Strip(got), string(glyph)+" "+label+" ⠋ [loading]"), style, got)
				require.That(t, strings.Contains(got, "38;2;18;52;86m"+string(glyph)), "expected theme accent", got)
				require.That(t, ansi.StringWidth(string(glyph)) == 1 && ansi.StringWidth(got) == ansi.StringWidth(line), got)
			}
		}
		for i, line := range doc.Range(0, doc.LineCount()) {
			if i != first && i != second {
				require.That(t, doc.AnimateToolRow(i, line, th, 1) == line, style, i, line)
			}
		}
		require.That(t, strings.Contains(ansi.Strip(cached), "⠋ literal [loading] ⠋") && strings.Contains(ansi.Strip(cached), "[loa not exact"), cached)
		require.That(t, doc.FullText() == cached && spanText(marker) == "[loading]", "frame changed cached text or projection")
		live.Update(&doc, items, th, opts, len(items))
		require.That(t, doc.FullText() == cached && len(doc.loadingRows) == 2 && doc.loadingRows[0] == first, "cache lost offsets")
		done := item
		done.Display = &view.ToolDisplay{Plugin: "fixture", Blocks: []view.DisplayBlock{{Kind: "list", Rows: rows[2:]}}}
		live.Update(&doc, append(items[:3:3], done), th, opts, 3)
		require.That(t, !doc.HasToolAnimation() && strings.Contains(doc.FullText(), "literal [loading] ⠋"), "stale loading marker", doc.FullText())
	}
}

func TestToolDisplayTimedCardTitle(t *testing.T) {
	item := displayFixture()
	item.ToolName = "工具名"
	item.Display.Title = []view.PluginSpan{{Text: "3 executor 1 review"}}
	item.Display.Badge = nil
	item.Display.Timer = &view.DisplayTimer{StartedAt: 1000, FinishedAt: 42000}
	th := testTheme()
	th.Dim = "#224466"
	for _, expanded := range []bool{false, true} {
		item.Display.Expanded = expanded
		lines, _ := displayCard(item, th, Options{}, 80)
		require.That(t, strings.Contains(ansi.Strip(lines[0]), "工具名 3 executor 1 review · 41s"), lines[0])
		require.That(t, strings.Contains(lines[0], paint(" · 41s", th.Dim)), lines[0])
		// The host's tool name is plain text and the task count is dim.
		require.That(t, !strings.Contains(lines[0], paint("工具名 ", th.Accent)), lines[0])
		require.That(t, strings.Contains(lines[0], paint("3 executor 1 review", th.Dim)), lines[0])
	}
	// An explicit plugin tone wins over the dim default.
	item.Display.Title = []view.PluginSpan{{Text: "failed", Tone: "danger"}}
	lines, _ := displayCard(item, th, Options{}, 80)
	require.That(t, strings.Contains(lines[0], paint("failed", th.Error)), lines[0])
}

func TestToolDisplayRichCompactRows(t *testing.T) {
	item := displayFixture()
	item.Display.Expanded = true
	meta := []view.PluginSpan{{Text: "normal · 14 turns · ↑420K ↓68K", Tone: "dim"}}
	timer := &view.DisplayTimer{StartedAt: 1000, FinishedAt: 776000}
	right := "normal · 14 turns · ↑420K ↓68K · 12m55s"
	long := "实现子会话紧凑布局\n并且保证非常长的中文标题"
	item.Display.Blocks = []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{
		{Marker: []view.PluginSpan{{Text: "✓", Tone: "success"}}, MarkerLabel: "completed", Spans: []view.PluginSpan{{Text: "任务标题"}}, Hint: []view.PluginSpan{{Text: "bash command=ls -la /var/log/really/long/path", Tone: "dim"}}, Meta: meta, Timer: timer, Open: &view.DisplayOpen{Kind: "subsession", Task: 1}},
		{Marker: []view.PluginSpan{{Text: "\x1b[2J✗", Tone: "danger"}}, Spans: []view.PluginSpan{{Text: long}}, Meta: meta, Timer: timer, Open: &view.DisplayOpen{Kind: "subsession", Task: 2}},
		{Spans: []view.PluginSpan{{Text: "Legacy"}}, Meta: meta, Open: &view.DisplayOpen{Kind: "subsession", Task: 3}},
	}}}
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2, config.MessageStyle3, config.MessageStylePane} {
		th := testTheme()
		th.MessageStyle = style
		th.Dim = "#224466"
		for _, width := range []int{1, 6, 12, 20, 24, 60, 72, 110} {
			lines, blocks := displayCard(item, th, Options{}, width)
			var tasks []Block
			for _, b := range blocks {
				if b.Role == "subsession" {
					tasks = append(tasks, b)
				}
			}
			for _, row := range lines {
				require.Thatf(t, ansi.StringWidth(row) <= width && !strings.Contains(row, "\x1b[2J"), "%s: %q exceeds %d", style, row, width)
				require.That(t, !strings.Contains(ansi.Strip(row), "completed"), style, width, row)
			}
			require.That(t, len(tasks) == 3, style, width, tasks)
			for i, task := range tasks {
				require.That(t, task.End-task.Start == 1 && task.InspectorTask == "subsession:"+string(rune('1'+i)), tasks)
				// The separate "sample · [fixture]" source line may wrap at the dot.
				plain := strings.TrimRight(ansi.Strip(lines[task.Start]), " │")
				require.That(t, !strings.HasSuffix(plain, "·") && !strings.Contains(plain, "·…") && !strings.Contains(plain, "· ·"), style, width, plain)
			}
			if width < 20 {
				continue
			}
			first, second := lines[tasks[0].Start], lines[tasks[1].Start]
			a, b, c := ansi.Strip(first), ansi.Strip(second), ansi.Strip(lines[tasks[2].Start])
			require.That(t, !strings.Contains(a, "↗") && !strings.Contains(b, "↗") && strings.Contains(c, "↗ Legacy"), a, b, c)
			require.That(t, strings.Contains(first, "38;2;164;173;129") && strings.Contains(second, "38;2;199;121;101"), "icon tones", first, second)
			switch width {
			case 20:
				// Very narrow: icon and title survive; hint and right side go.
				require.That(t, strings.Contains(a, "✓ 任务标题") && !strings.Contains(a, "bash") && !strings.Contains(a, "·") && !strings.Contains(a, "12m55s"), a)
				require.That(t, strings.Contains(b, "✗ 实现") && strings.Contains(b, "…"), b)
			case 24:
				require.That(t, strings.Contains(a, "✓ 任务标题") && strings.HasSuffix(strings.TrimRight(a, " │"), "normal…"), a)
			case 60:
				require.That(t, strings.Contains(a, "✓ 任务标题") && !strings.Contains(a, "bash") && strings.HasSuffix(strings.TrimRight(a, " │"), right), a)
			case 72:
				// The hint shortens first; the right side stays whole.
				require.That(t, strings.HasSuffix(strings.TrimRight(a, " │"), "✓ 任务标题 bash command=l…   "+right), a)
				require.That(t, strings.Contains(b, "✗ 实现") && strings.Contains(b, "…") && !strings.Contains(b, "并且保证非常长") && strings.HasSuffix(strings.TrimRight(b, " │"), right), b)
			case 110:
				for _, part := range []string{"bash command=ls -la /var/log/really/long/path", meta[0].Text, " · 12m55s"} {
					require.That(t, strings.Contains(first, paint(part, th.Dim)), part, first)
				}
				require.That(t, strings.Contains(a, "✓ 任务标题 bash command=ls -la /var/log/really/long/path   ") && strings.HasSuffix(strings.TrimRight(a, " │"), right), a)
				require.That(t, !strings.Contains(b, " · 实现") && strings.HasSuffix(strings.TrimRight(b, " │"), right), b)
			}
		}
	}
	item.Display.Detail = item.Display.Blocks
	detail := ansi.Strip(strings.Join(DisplayDetail(item, testTheme(), 120, nil, false).Lines, "\n"))
	require.That(t, strings.Contains(detail, "✓ 任务标题  bash command=ls") && strings.Contains(detail, right) && strings.Contains(detail, "✗ 实现") && strings.Contains(detail, "↗ Legacy"), detail)
	require.That(t, !strings.Contains(detail, "completed") && !strings.Contains(detail, "\x1b[2J"), detail)
}
