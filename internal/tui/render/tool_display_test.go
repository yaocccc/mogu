package render

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func TestDisplayReadOnlyChecklist(t *testing.T) {
	th := testTheme()
	th.Dim = "#667788"
	rows := []view.DisplayRow{
		{Marker: []view.PluginSpan{{Text: "✓"}}, Spans: []view.PluginSpan{{Text: "done", Tone: "dim", Strike: true}}},
		{Marker: []view.PluginSpan{{Text: "[load"}, {Text: "ing]"}}, Spans: []view.PluginSpan{{Text: "busy ⠋"}}},
		{Marker: []view.PluginSpan{{Text: "☐"}}, Spans: []view.PluginSpan{{Text: "todo"}}},
	}
	item := displayFixture()
	item.Display.Blocks = []view.DisplayBlock{{Kind: "list", Rows: rows}}
	want := paint("✓", "#6fcf94") + " \x1b[9m" + paint("done", th.Dim) + "\x1b[29m"
	page := DisplayBlocks(item.Display.Blocks, th, 25, nil, "read")
	require.That(t, len(page.Lines) == 3 && page.Lines[0] == want && len(page.Buttons)+len(page.Targets) == 0, page)
	require.That(t, page.Lines[2] == paint("☐", th.Dim)+" "+paint("todo", th.Text), page.Lines[2])
	var doc Document
	var live LiveTranscript
	live.Update(&doc, []view.Item{item}, th, Options{ToolViews: true, Width: 84, ExpandTools: true}, 0)
	require.That(t, strings.Contains(doc.FullText(), want) && strings.Contains(ansi.Strip(doc.FullText()), "Review"), doc.FullText())
	require.That(t, strings.Contains(ansi.Strip(doc.FullText()), " busy ⠋"), doc.FullText())
	for _, b := range doc.Blocks {
		require.That(t, b.InspectorTask == "", b)
	}
	require.That(t, rows[0].Checked == nil && spanText(rows[1].Marker) == "[loading]")
}

func TestSummaryHeadingColors(t *testing.T) {
	th := testTheme()
	th.Text, th.Accent, th.Dim = "#abcdef", "#123456", "#667788"
	bold := func(text, tone string) string {
		return pluginStyle{theme: th}.paint(text, view.PluginSpan{Bold: true, Tone: tone})
	}
	body := []view.DisplayBlock{
		{Kind: "section", Label: "Inner"},
		{Kind: "heading", Spans: []view.PluginSpan{{Text: "Title"}, {Text: "!", Tone: "accent"}}},
	}
	cards := []view.DisplayBlock{
		{Kind: "section", Label: "PLAN", Blocks: body},
		{Kind: "section", Label: "WORKERS"},
	}
	divider := paint("──────────", th.Dim)
	state := DisplayState{Folds: map[string]bool{"panel/0": false}}
	now := time.Now()
	page := state.Summary(cards, nil, th, 10, "panel", now)
	require.That(t, page.Lines[0] == bold("PLAN", "")+"     "+paint("›", th.Text), page.Lines)
	require.That(t, len(page.Lines) == 3 && page.Lines[1] == divider, page.Lines)
	state.Folds["panel/0"] = true
	page = state.Summary(cards, nil, th, 10, "panel", now)
	require.That(t, page.Lines[0] == bold("PLAN", "")+"     "+paint("⌄", th.Text), page.Lines)
	require.That(t, page.Lines[1] == bold("⌄ Inner", ""), page.Lines)
	require.That(t, page.Lines[2] == bold("Title", "")+bold("!", "accent"), page.Lines)
	require.That(t, len(page.Lines) == 5 && page.Lines[3] == divider, page.Lines)
	require.That(t, len(page.Buttons) == 3 && page.Buttons[2].Y == 4, page.Buttons)
	other := state.Display(body, th, 10, "other", false, now)
	require.That(t, other.Lines[0] == bold("⌄ Inner", "accent"), other.Lines)
	require.That(t, other.Lines[1] == bold("Title", "accent")+bold("!", "accent"), other.Lines)
}

func TestSummaryTaskStatus(t *testing.T) {
	th := testTheme()
	th.Dim = "#667788"
	list := view.DisplayBlock{Kind: "list"}
	for i, status := range []string{"completed", "running", "in_progress", "pending"} {
		marker := []string{"✓", "[loading]", "[loading]", "☐"}[i]
		list.Rows = append(list.Rows, view.DisplayRow{
			Marker: []view.PluginSpan{{Text: marker}}, MarkerLabel: status,
			Spans: []view.PluginSpan{{Text: status, Strike: status == "completed"}},
		})
	}
	var state DisplayState
	page := state.Summary([]view.DisplayBlock{{Kind: "section", Label: "PLAN", Blocks: []view.DisplayBlock{list}}}, nil, th, 20, "panel", time.Now())
	require.That(t, len(page.Lines) == 5 && strings.Contains(ansi.Strip(page.Lines[0]), "PLAN 1/4"), page)
	require.That(t, page.Lines[1] == paint("✓", "#6fcf94")+" "+paint("completed", th.Dim), page.Lines[1])
	require.That(t, ansi.Strip(strings.Join(page.Lines[2:], "\n")) == " running\n in_progress\n☐ pending", page.Lines)
	list.Rows[1].Marker[0].Text = "☐"
	page = state.Summary([]view.DisplayBlock{{Kind: "section", Label: "PLAN", Blocks: []view.DisplayBlock{list}}}, nil, th, 20, "panel", time.Now())
	require.That(t, ansi.Strip(page.Lines[2]) == "☐ running", page.Lines)
}

func TestSummaryRowStats(t *testing.T) {
	th := testTheme()
	th.Dim = "#667788"
	now := time.Unix(753, 0)
	timer := &view.DisplayTimer{StartedAt: 1000}
	row := view.DisplayRow{
		Marker: []view.PluginSpan{{Text: "[loading]"}}, Spans: []view.PluginSpan{{Text: "Review"}},
		Meta: []view.PluginSpan{{Text: "deep · executor"}}, Timer: timer,
	}
	list := view.DisplayBlock{Kind: "list", Rows: []view.DisplayRow{row}}
	cards := []view.DisplayBlock{{Kind: "section", Label: "Tasks", Blocks: []view.DisplayBlock{list}}}
	var state DisplayState
	page := state.Summary(cards, nil, th, 24, "panel", now)
	require.That(t, len(page.Lines) == 3 && page.Lines[1] == paint(loadingGlyph, th.Accent)+" "+paint("Review", th.Text), page)
	stats := "  " + paint("deep · executor", th.Dim) + " " + paint("12m32s", th.Dim)
	require.That(t, page.Lines[2] == stats, page.Lines)
	require.That(t, page.LiveSecond == now.Unix() && len(page.LiveRows) == 1 && page.LiveRows[0] == 2, page)
	timer.FinishedAt = now.UnixMilli()
	page = state.Summary(cards, nil, th, 24, "panel", now.Add(time.Minute))
	require.That(t, page.Lines[2] == stats && page.LiveSecond == 0 && len(page.LiveRows) == 0, page)
	ordinary := state.Display([]view.DisplayBlock{list}, th, 48, "panel", false, now)
	want := " Review  deep · executor · 12m32s"
	require.That(t, ansi.Strip(strings.Join(ordinary.Lines, "\n")) == want, ordinary)
	nested := []view.DisplayBlock{{Kind: "section", Label: "Outer", Blocks: cards}}
	page = state.Summary(nested, nil, th, 48, "panel", now)
	require.That(t, len(page.Lines) == 3 && strings.TrimSpace(ansi.Strip(page.Lines[2])) == want, page)

	metaOnly, timerOnly := row, row
	metaOnly.Timer, timerOnly.Meta = nil, nil
	metaOnly.Marker = []view.PluginSpan{{Text: "审"}}
	metaOnly.Meta = []view.PluginSpan{{Text: "ready", Tone: "success"}}
	cards[0].Blocks[0].Rows = []view.DisplayRow{metaOnly, timerOnly}
	page = state.Summary(cards, nil, th, 10, "panel", now)
	require.That(t, len(page.Lines) == 5 && page.Lines[2] == "   "+paint("ready", th.Success) && ansi.Strip(page.Lines[4]) == "    12m32s", page)
}

func TestSummaryRowWidths(t *testing.T) {
	row := view.DisplayRow{
		Marker: []view.PluginSpan{{Text: "→"}}, Spans: []view.PluginSpan{{Text: "标题 👩‍💻 more text"}},
		Meta: []view.PluginSpan{{Text: "中文 · details"}}, Timer: &view.DisplayTimer{StartedAt: 1000},
	}
	list := view.DisplayBlock{Kind: "list", Rows: []view.DisplayRow{row}}
	cards := []view.DisplayBlock{{Kind: "section", Label: "Tasks", Blocks: []view.DisplayBlock{list}}}
	var state DisplayState
	for width := 1; width <= 13; width++ {
		page := state.Summary(cards, nil, testTheme(), width, "panel", time.Unix(753, 0))
		require.That(t, len(page.Lines) == 3, width, page)
		for _, line := range page.Lines {
			require.That(t, ansi.StringWidth(line) <= width, width, line)
		}
		stats := ansi.Strip(page.Lines[2])
		require.That(t, TimerVisible(page.LiveRows, 2, 1) == (width >= 6), width, page.LiveRows)
		if width >= 6 {
			require.That(t, strings.HasSuffix(stats, "12m32s") && ansi.StringWidth(stats) == width, width, stats)
		}
		if width == 13 {
			require.That(t, ansi.Strip(page.Lines[1]) == "→ 标题 👩‍💻 mo…" && stats == "  中…  12m32s", page)
		}
	}
}

func TestSummaryChecklistProgress(t *testing.T) {
	th := testTheme()
	row := view.DisplayRow{Marker: []view.PluginSpan{{Text: "✓"}}, Spans: []view.PluginSpan{{Text: "done"}}}
	list := view.DisplayBlock{Kind: "list", Rows: []view.DisplayRow{row}}
	partial := list
	partial.Omitted = 3
	nested := view.DisplayBlock{Kind: "section", Label: "Inner", Blocks: []view.DisplayBlock{{Kind: "text", Text: "child"}}}
	var state DisplayState
	now := time.Now()
	for _, tc := range []struct {
		body []view.DisplayBlock
		want string
	}{
		{[]view.DisplayBlock{list}, "进度清… 1/1  ⌄"},
		{[]view.DisplayBlock{partial}, "进度清单列表 ⌄"},
		{[]view.DisplayBlock{list, nested}, "进度清单列表 ⌄"},
		{[]view.DisplayBlock{{Kind: "list"}}, "进度清单列表 ⌄"},
	} {
		cards := []view.DisplayBlock{{Kind: "section", Label: "进度清单列表", Blocks: tc.body}}
		page := state.Summary(cards, nil, th, 14, "panel", now)
		require.That(t, ansi.Strip(page.Lines[0]) == tc.want, page)
		require.That(t, len(page.Buttons) > 0 && page.Buttons[0].Fold && page.Buttons[0].Width == 14)
	}
	page := state.Summary([]view.DisplayBlock{{Kind: "section", Label: "Outer", Blocks: []view.DisplayBlock{nested}}}, nil, th, 14, "panel", now)
	require.That(t, len(page.Lines) == 3 && ansi.Strip(page.Lines[1]) == "⌄ Inner" && ansi.Strip(page.Lines[2]) == "  child", page)
	for width := 1; width <= 7; width++ {
		tiny := state.Summary([]view.DisplayBlock{{Kind: "section", Label: "标题", Blocks: []view.DisplayBlock{list}}}, nil, th, width, "panel", now)
		require.That(t, len(tiny.Buttons) == 1 && tiny.Buttons[0].Width == width && tiny.Buttons[0].X == 0, width, tiny)
		require.That(t, ansi.StringWidth(tiny.Lines[0]) == width && strings.HasSuffix(ansi.Strip(tiny.Lines[0]), "⌄"), width, tiny)
	}
	ordinary := state.Display([]view.DisplayBlock{nested}, th, 14, "panel", false, now)
	require.That(t, ansi.Strip(ordinary.Lines[0]) == "⌄ Inner" && ordinary.Buttons[0].Width == 7, ordinary)
}

func TestDisplayChecklistBoundaries(t *testing.T) {
	th := testTheme()
	first := view.DisplayRow{Marker: []view.PluginSpan{{Text: "✓"}}, Spans: []view.PluginSpan{{Text: "plain"}}}
	for _, change := range []func(*view.DisplayRow){
		func(r *view.DisplayRow) { r.Marker = []view.PluginSpan{{Text: "•"}} },
		func(r *view.DisplayRow) { r.Marker = []view.PluginSpan{{Text: "[loading] "}} },
		func(r *view.DisplayRow) { r.Spans = nil },
		func(r *view.DisplayRow) { r.Spans = []view.PluginSpan{{Text: "　 "}} },
		func(r *view.DisplayRow) { r.Checked = new(false) },
		func(r *view.DisplayRow) { r.Action = &view.DisplayAction{ID: "a", Label: "open"} },
		func(r *view.DisplayRow) { r.Actions = []view.DisplayAction{{ID: "a", Label: "open"}} },
		func(r *view.DisplayRow) { r.Open = &view.DisplayOpen{Kind: "subsession"} },
		func(r *view.DisplayRow) { r.Collapsed = true },
		func(r *view.DisplayRow) { r.Blocks = []view.DisplayBlock{{Kind: "text", Text: "child"}} },
		func(r *view.DisplayRow) { r.Timer = &view.DisplayTimer{StartedAt: 1000} },
		func(r *view.DisplayRow) { r.Hint = first.Spans },
		func(r *view.DisplayRow) { r.Meta = first.Spans },
	} {
		second := first
		change(&second)
		page := DisplayBlocks([]view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{first, second}}}, th, 24, nil, "")
		require.That(t, ansi.Strip(page.Lines[0]) == "✓ plain" && !strings.Contains(page.Lines[0], "\x1b[9m"), second, page)
	}
}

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
			{Kind: "list", Omitted: 12, Rows: []view.DisplayRow{{Spans: []view.PluginSpan{{Text: "task"}}, Meta: []view.PluginSpan{{Text: "meta"}}, Timer: &view.DisplayTimer{StartedAt: 1000}, Key: "73", Action: &view.DisplayAction{ID: "id73", Label: "Open"}, Blocks: []view.DisplayBlock{{Kind: "text", Text: "child"}}}}},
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

func TestToolDisplayIgnoresLegacyDetail(t *testing.T) {
	item := displayFixture()
	for _, generic := range []bool{true, false} {
		item.Display.GenericDetail = generic
		plain := ansi.Strip(strings.Join(ToolResultRows(item, testTheme(), 80), "\n"))
		require.That(t, strings.Contains(plain, "ORIGINAL") && !strings.Contains(plain, "DETAIL"), plain)
	}
}

func TestToolCardDoesNotDependOnPluginName(t *testing.T) {
	item := view.Item{ID: "p", Role: "toolResult", ToolName: "update_plan", HasResult: true, Text: "Plan updated",
		Display: &view.ToolDisplay{Plugin: "updatePlan", Expanded: true, Blocks: []view.DisplayBlock{
			{Kind: "list", Rows: []view.DisplayRow{{Marker: []view.PluginSpan{{Text: "☐"}}, Spans: []view.PluginSpan{{Text: "Next task"}}}}},
		}}}
	var cache TranscriptCache
	doc := cache.Transcript([]view.Item{item}, testTheme(), Options{ToolViews: true, ExpandTools: true, Width: 94})
	text := ansi.Strip(doc.FullText())
	require.That(t, strings.Contains(text, "Next task") && strings.Contains(text, "[updatePlan]"), text)
}

func TestToolDisplayCardLayout(t *testing.T) {
	item := displayFixture()
	for _, style := range []string{"", config.MessageStyle2, config.MessageStyle3, config.MessageStylePane} {
		th := testTheme()
		th.MessageStyle = style
		opts := Options{ToolViews: true, Width: 94, Expanded: map[string]bool{"tool-group:abc": true}, displaySecond: 18}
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
			case "toolView":
				found = true
				require.That(t, b.InspectorTask == "73" && b.InspectorTarget == "id73", b)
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
	opts := Options{ToolViews: true, Width: 90, ExpandTools: true, displaySecond: 11}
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
		lines, _ := displayCard(item, testTheme(), Options{ToolViews: true}, 80)
		plain := ansi.Strip(strings.Join(lines, "\n"))
		require.That(t, strings.Count(plain, "[fixture]") == 1 && !strings.Contains(plain, "fixture · [fixture]"), plain)
	}
}

func TestDisplayHeaderLoading(t *testing.T) {
	item := displayFixture()
	item.ToolName, item.Display.Badge = "fixture", nil
	item.Display.Blocks = []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{{
		Marker: []view.PluginSpan{{Text: "[loading]"}}, Spans: []view.PluginSpan{{Text: "first"}},
		Key: "0", Action: &view.DisplayAction{ID: "id0", Label: "Open"},
	}}}}
	th := testTheme()
	th.MessageStyle = config.MessageStyle3
	// A truncated header repeats the full heading on two wrapped lines.
	for _, tc := range []struct{ width, first int }{{80, 1}, {20, 3}} {
		lines, blocks := displayCard(item, th, Options{ToolViews: true}, tc.width)
		plain := ansi.Strip(strings.Join(lines, "\n"))
		require.That(t, !strings.Contains(plain, "[fixture]") && strings.Contains(plain, "fixture Review"), plain)
		require.That(t, blocks[1].Start == tc.first && strings.Contains(ansi.Strip(lines[tc.first]), " first"), plain)
	}
	item.Display.Title = nil
	lines, _ := displayCard(item, th, Options{ToolViews: true}, 80)
	require.That(t, len(lines) == 2 && strings.Contains(ansi.Strip(lines[0]), "fixture"), lines)
	item.ToolName = "other"
	lines, _ = displayCard(item, th, Options{ToolViews: true}, 80)
	require.That(t, strings.Contains(ansi.Strip(lines[1]), "other · [fixture]"), lines)
}

func TestToolDisplayChecklistParentTarget(t *testing.T) {
	item := displayFixture()
	item.Display.Blocks = []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{{
		Spans: []view.PluginSpan{{Text: "Parent"}}, Key: "42", Action: &view.DisplayAction{ID: "id42", Label: "Open"},
		Blocks: []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{
			{Marker: []view.PluginSpan{{Text: "✓"}}, Spans: []view.PluginSpan{{Text: "Read"}}},
			{Marker: []view.PluginSpan{{Text: "☐"}}, Spans: []view.PluginSpan{{Text: "Verify"}}},
		}}},
	}}}}
	lines, blocks := displayCard(item, testTheme(), Options{ToolViews: true}, 80)
	require.That(t, len(blocks) == 2 && blocks[1].InspectorTask == "42", blocks)
	target := blocks[1]
	require.That(t, target.End == target.Start+3 && strings.Contains(lines[target.Start], "Parent") &&
		strings.Contains(lines[target.End-1], "Verify"), target, lines)
}

func TestToolDisplayFlatCardsAndChildTargets(t *testing.T) {
	item := displayFixture()
	item.EstimatedTokens = 12300
	item.Display.Blocks = []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{
		{Spans: []view.PluginSpan{{Text: "First task"}}, Key: "42", Action: &view.DisplayAction{ID: "id42", Label: "Open"}},
		{Spans: []view.PluginSpan{{Text: "Second task"}}, Key: "17", Action: &view.DisplayAction{ID: "id17", Label: "Open"}},
	}}}
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2, config.MessageStyle3, config.MessageStylePane} {
		th := testTheme()
		th.MessageStyle = style
		lines, blocks := displayCard(item, th, Options{ToolViews: true}, 80)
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
			require.That(t, b.Start+1 == b.End && strings.Contains(lines[b.Start], title) && b.InspectorTask == []string{"42", "17"}[i], b, plain)
		}
		for _, width := range []int{1, 6, 9, 14, 35, 78} {
			rows, _ := displayCard(item, th, Options{ToolViews: true}, width)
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
		page := RawTool(item, testTheme(), 80)
		text := ansi.Strip(strings.Join(page, "\n"))
		require.That(t, strings.Contains(text, tc.want), text)
	}
}

func TestToolDisplayLegacyChildInert(t *testing.T) {
	it := displayFixture()

	it.Display.Blocks = []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{{Key: "0", Spans: []view.PluginSpan{{Text: "OLD"}}, Open: &view.DisplayOpen{Kind: "subsession", Task: 0}}}}}

	lines, blocks := displayCard(it, testTheme(), Options{ToolViews: true, ExpandTools: true}, 80)
	require.That(t, len(blocks) == 1 && strings.Contains(ansi.Strip(strings.Join(lines, "")), "OLD"), lines, blocks)
}

func TestToolDisplaySafeDetailAndRaw(t *testing.T) {
	item := displayFixture()
	item.Arguments = []byte(`{"secret":"ARG"}`)
	item.Details = []byte(`{"data":"NATIVE"}`)
	item.Display.Detail = append(item.Display.Detail, view.DisplayBlock{Kind: "line", Spans: []view.PluginSpan{{Text: "A\x1b["}, {Text: "2J\u202eB"}}}, view.DisplayBlock{Kind: "markdown", Text: "**hi** \x1b]52;c;secret\aend"})
	rows := DisplayIntro(item.Display.Detail, testTheme(), 80, nil).Lines
	plain := ansi.Strip(strings.Join(rows, "\n"))
	require.That(t, strings.Contains(plain, "AB") && strings.Contains(plain, "hi end") && !strings.ContainsAny(plain, "\u202e\x07") && !strings.Contains(plain, "secret") && !strings.Contains(plain, "ORIGINAL"), plain)
	plain = ansi.Strip(strings.Join(RawTool(item, testTheme(), 80), "\n"))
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

	doc := Transcript([]view.Item{item}, testTheme(), Options{Width: 90, ExpandTools: true})
	require.That(t, !strings.Contains(doc.FullText(), "Review"), doc.FullText())
}

func TestToolDisplayCompactChildRows(t *testing.T) {
	item := displayFixture()
	item.Display.Expanded = true
	meta := []view.PluginSpan{{Text: "✓ completed", Tone: "success"}, {Text: "  normal", Tone: "muted"}}
	long := "实现子会话紧凑布局\n并且保证非常长的中文标题在窄终端里安全省略"
	item.Display.Blocks = []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{
		{Spans: []view.PluginSpan{{Text: long, Bold: true}}, Meta: meta, Timer: &view.DisplayTimer{StartedAt: 1000, FinishedAt: 65000}, Key: "3", Action: &view.DisplayAction{ID: "id3", Label: "Open"}},
		{Spans: []view.PluginSpan{{Text: "Short\x1b[2J"}}, Meta: meta, Key: "4", Action: &view.DisplayAction{ID: "id4", Label: "Open"}},
		{Spans: []view.PluginSpan{{Text: "Nested"}}, Meta: meta, Key: "5", Action: &view.DisplayAction{ID: "id5", Label: "Open"}, Blocks: []view.DisplayBlock{{Kind: "text", Text: "child"}}},
	}}}
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2, config.MessageStyle3, config.MessageStylePane} {
		th := testTheme()
		th.MessageStyle = style
		for _, width := range []int{1, 6, 12, 20, 32, 80} {
			lines, blocks := displayCard(item, th, Options{ToolViews: true}, width)
			var tasks []Block
			for _, b := range blocks {
				if b.Role == "toolView" {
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
			for i, key := range []string{"3", "4", "5"} {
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
	detail := ansi.Strip(strings.Join(DisplayIntro(item.Display.Blocks, testTheme(), 80, nil).Lines, "\n"))
	require.That(t, strings.Contains(detail, "并且保证") && strings.Contains(detail, "1m4s"), "detail keeps full wrapped rows", detail)
}

func TestDisplayLoadingMarker(t *testing.T) {
	marker := []view.PluginSpan{{Text: "[load", Tone: "danger"}, {Text: "ing]"}}
	rows := []view.DisplayRow{
		{Marker: marker, Spans: []view.PluginSpan{{Text: "compact ⠋ [loading]"}}, Key: "7", Action: &view.DisplayAction{ID: "id7", Label: "Open"}},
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
		opts := Options{ToolViews: true, Width: 84, ExpandTools: true}
		live.Update(&doc, items, th, opts, 0)
		cached := doc.FullText()
		require.That(t, strings.Count(cached, "") == 2 && !doc.HasToolAnimation() && doc.LiveSecond == 0, style, cached)
		var task Block
		for _, b := range doc.Blocks {
			if b.InspectorTask == "7" {
				task = b
			}
		}
		require.That(t, task.InspectorTask == "7" && task.End == task.Start+1, style, task)
		for j, label := range []string{"compact", "wrapped"} {
			row := task.Start + j
			line := doc.Line(row)
			require.That(t, strings.Contains(ansi.Strip(line), " "+label+" ⠋ [loading]"), style, line)
			require.That(t, strings.Contains(line, "38;2;18;52;86m"), "expected theme accent", line)
			require.That(t, doc.AnimateToolRow(row, line, th, 1) == line, "loading glyph changed across frames")
		}
		require.That(t, strings.Contains(doc.Line(task.End+1), "⠋ continuation"), style, cached)
		require.That(t, strings.Contains(ansi.Strip(cached), "⠋ literal [loading] ⠋") && strings.Contains(ansi.Strip(cached), "[loa not exact"), cached)
		require.That(t, doc.FullText() == cached && spanText(marker) == "[loading]", "frame changed cached text or projection")
		live.Update(&doc, items, th, opts, len(items))
		require.That(t, doc.FullText() == cached, "cache lost loading markers")
		done := item
		done.Display = &view.ToolDisplay{Plugin: "fixture", Blocks: []view.DisplayBlock{{Kind: "list", Rows: rows[2:]}}}
		live.Update(&doc, append(items[:3:3], done), th, opts, 3)
		require.That(t, !strings.Contains(doc.FullText(), "") && strings.Contains(doc.FullText(), "literal [loading] ⠋"), "stale loading marker", doc.FullText())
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
		lines, _ := displayCard(item, th, Options{ToolViews: true}, 80)
		require.That(t, strings.Contains(ansi.Strip(lines[0]), "工具名 3 executor 1 review · 41s"), lines[0])
		require.That(t, strings.Contains(lines[0], paint(" · 41s", th.Dim)), lines[0])
		// The host's tool name is plain text and the task count is dim.
		require.That(t, !strings.Contains(lines[0], paint("工具名 ", th.Accent)), lines[0])
		require.That(t, strings.Contains(lines[0], paint("3 executor 1 review", th.Dim)), lines[0])
	}
	// An explicit plugin tone wins over the dim default.
	item.Display.Title = []view.PluginSpan{{Text: "failed", Tone: "danger"}}
	lines, _ := displayCard(item, th, Options{ToolViews: true}, 80)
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
		{Marker: []view.PluginSpan{{Text: "✓", Tone: "success"}}, MarkerLabel: "completed", Spans: []view.PluginSpan{{Text: "任务标题"}}, Hint: []view.PluginSpan{{Text: "bash command=ls -la /var/log/really/long/path", Tone: "dim"}}, Meta: meta, Timer: timer, Key: "1", Action: &view.DisplayAction{ID: "id1", Label: "Open"}},
		{Marker: []view.PluginSpan{{Text: "\x1b[2J✗", Tone: "danger"}}, Spans: []view.PluginSpan{{Text: long}}, Meta: meta, Timer: timer, Key: "2", Action: &view.DisplayAction{ID: "id2", Label: "Open"}},
		{Spans: []view.PluginSpan{{Text: "Legacy"}}, Meta: meta, Key: "3", Action: &view.DisplayAction{ID: "id3", Label: "Open"}},
	}}}
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2, config.MessageStyle3, config.MessageStylePane} {
		th := testTheme()
		th.MessageStyle = style
		th.Dim = "#224466"
		for _, width := range []int{1, 6, 12, 20, 24, 60, 72, 110} {
			lines, blocks := displayCard(item, th, Options{ToolViews: true}, width)
			var tasks []Block
			for _, b := range blocks {
				if b.Role == "toolView" {
					tasks = append(tasks, b)
				}
			}
			for _, row := range lines {
				require.Thatf(t, ansi.StringWidth(row) <= width && !strings.Contains(row, "\x1b[2J"), "%s: %q exceeds %d", style, row, width)
				require.That(t, !strings.Contains(ansi.Strip(row), "completed"), style, width, row)
			}
			require.That(t, len(tasks) == 3, style, width, tasks)
			for i, task := range tasks {
				require.That(t, task.End-task.Start == 1 && task.InspectorTask == ""+string(rune('1'+i)), tasks)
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
	detail := ansi.Strip(strings.Join(DisplayIntro(item.Display.Blocks, testTheme(), 120, nil).Lines, "\n"))
	require.That(t, strings.Contains(detail, "✓ 任务标题  bash command=ls") && strings.Contains(detail, right) && strings.Contains(detail, "✗ 实现") && strings.Contains(detail, "• Legacy"), detail)
	require.That(t, !strings.Contains(detail, "completed") && !strings.Contains(detail, "\x1b[2J"), detail)
}
