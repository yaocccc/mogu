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

func TestPluginChecklistStyleAndProgress(t *testing.T) {
	t.Parallel()
	theme := testTheme()
	theme.Dim = "#667788"
	state := &DisplayState{}
	card := view.PluginCard{ID: "demo.tasks", Title: "TODO", Text: "legacy", Blocks: []view.DisplayBlock{
		{Kind: "list", Key: "tasks"},
		{Kind: "text", Spans: []view.PluginSpan{{Text: "No tasks...", Tone: "accent"}}},
	}}
	empty := pluginWidget(card, state).body(Dashboard{}, 38, theme)
	require.That(t, len(empty.rows) == 1 && empty.rows[0] == paint("No tasks...", theme.Accent) && len(empty.buttons) == 0, empty)
	header := func(want string) {
		t.Helper()
		w := pluginWidget(card, state)
		for _, th := range []config.Theme{theme, zhTheme()} {
			rows := w.header(38, th)
			require.That(t, len(rows) == 1)
			plain := ansi.Strip(rows[0])
			require.That(t, strings.HasPrefix(plain, "☑ TODO ") && strings.HasSuffix(plain, want) && ansi.StringWidth(plain) == 38, plain)
		}
	}
	header("0/0")
	card.Blocks = card.Blocks[:1]
	rows := []view.DisplayRow{
		{Key: "a", Spans: []view.PluginSpan{{Text: "在首页显示"}}, Checked: new(true)},
		{Key: "b", Spans: []view.PluginSpan{{Text: "在侧栏显示"}}, Checked: new(true)},
		{Key: "c", Spans: []view.PluginSpan{{Text: "手动管理跨会话共享的任务清单"}}, Action: &view.DisplayAction{ID: "c", Label: "Mark complete"}, Checked: new(false)},
	}
	card.Blocks[0].Rows = rows
	header("2/3")
	w := pluginWidget(card, state)
	body := w.body(Dashboard{}, 38, theme)
	require.That(t, len(body.rows) == 3 && len(body.buttons) == 1 && body.buttons[0].ActionID == "c" && body.buttons[0].Y == 2, body)
	for _, compact := range []bool{true, false} {
		for i, a := range rows {
			rows, btn := pluginActionRows(card.ID, a, 38, theme, compact)
			if i < 2 {
				want := paint("✓", "#6fcf94") + " \x1b[9m" + paint(a.Spans[0].Text, theme.Dim) + "\x1b[29m"
				require.That(t, rows[0] == want && btn.Width == 0, rows)
			} else {
				require.That(t, rows[0] == paint("☐", theme.Dim)+" "+paint(a.Spans[0].Text, theme.Text) && btn.X == 0 && btn.Width == 38, rows, btn)
			}
		}
	}
	rows[2].Checked, rows[2].Action = new(true), nil
	header("3/3")
	finished := pluginWidget(card, state).body(Dashboard{}, 9, theme)
	require.That(t, len(finished.rows) > 3 && len(finished.buttons) == 0)
	for _, line := range finished.rows {
		require.That(t, strings.Contains(line, "\x1b[9m") && strings.HasSuffix(line, "\x1b[29m") && ansi.StringWidth(line) <= 9, line)
	}
	rows[2].Action = &view.DisplayAction{ID: "c", Label: "Reopen"}
	active := pluginWidget(card, state).body(Dashboard{}, 9, theme)
	require.That(t, len(active.buttons) > 1, "wrapped completed task should be clickable on every line")
	for _, b := range active.buttons {
		require.That(t, b.ActionID == "c" && b.X == 0 && b.Width == 9 && active.rows[b.Y] == finished.rows[b.Y], b)
	}
	// A mixed list does not advertise checklist progress.
	rows[0].Checked = nil
	rows[2].Action = &view.DisplayAction{ID: "c", Label: "\x1b[2J"}
	bad := pluginWidget(card, state)
	require.That(t, bad.scope == "" && len(bad.body(Dashboard{}, 40, theme).buttons) == 0)
}

func TestPluginInlineActionGeometry(t *testing.T) {
	t.Parallel()
	th := testTheme()
	th.Dim, th.CardBackground = "#112233", "#123456"
	a := view.DisplayRow{Action: &view.DisplayAction{ID: "task", Label: "Go"}, Spans: []view.PluginSpan{
		{Text: "  中文 ", Bold: true, Tone: "danger"}, {Text: " 任务列表", Italic: true, Code: true},
	}}
	for _, checked := range []*bool{nil, new(false), new(true)} {
		a.Checked = checked
		if checked != nil {
			a.Actions = []view.DisplayAction{{ID: "delete", Icon: "delete", Label: "Delete task"}}
		}
		plain := a
		plain.Spans = []view.PluginSpan{{Text: spanText(a.Spans)}}
		for _, compact := range []bool{false, true} {
			for w := 1; w <= 28; w++ {
				rows, btn := pluginActionRows("card", a, w, th, compact)
				want, hit := pluginActionRows("card", plain, w, th, compact)
				require.That(t, btn == hit && len(rows) == len(want), w, rows, btn, hit)
				for i, row := range rows {
					require.That(t, ansi.Strip(row) == ansi.Strip(want[i]) && ansi.StringWidth(row) <= w, w, row, want[i])
				}
			}
		}
		const w = 28
		rows, btn := pluginActionRows("card", a, w, th, false)
		row := rows[0]
		require.That(t, strings.Contains(row, "\x1b[1;") && strings.Contains(row, "\x1b[3;") && strings.Contains(row, "48;2;18;52;86"), row)
		if checked == nil {
			require.That(t, strings.HasSuffix(row, paint("[Go]", th.Accent)) && btn.X == w-4 && btn.Width == 4, row, btn)
		}
		if checked != nil && *checked {
			require.That(t, strings.HasPrefix(row, paint("✓", taskCheckColor(th))+" ") && strings.Count(row, "38;2;17;34;51") == 2, row)
			require.That(t, strings.Count(row, "\x1b[9m") == 2 && strings.Count(row, "\x1b[29m") == 2, row)
			hover := btn.HoverRow(row, w-2, th)
			require.That(t, strings.LastIndex(hover, "\x1b[29m") < strings.Index(hover, "✗") && strings.HasSuffix(ansi.Strip(hover), " ✗ "), hover)
		}
	}
}

func TestPluginChecklistGreenCheck(t *testing.T) {
	t.Parallel()
	for _, name := range config.ThemeNames() {
		th, err := config.LoadTheme(name)
		require.NoError(t, err)
		rgb, ok := themeRGB(taskCheckColor(th))
		require.That(t, ok && rgb[1] > max(rgb[0], rgb[2]), name, rgb)
	}
	light := config.Theme{Background: "#ffffff", Success: "#286983"}
	require.That(t, taskCheckColor(light) == "#1f7d48")
}

func TestPluginChecklistDeleteControl(t *testing.T) {
	t.Parallel()
	th := testTheme()
	a := view.DisplayRow{Spans: []view.PluginSpan{{Text: "完成项目"}}, Checked: new(true), Actions: []view.DisplayAction{{ID: "remove", Label: "Delete task", Icon: "delete"}}}
	for w := 1; w <= 52; w++ {
		for _, compact := range []bool{false, true} {
			rows, btn := pluginActionRows("demo.tasks", a, w, th, compact)
			for _, row := range rows {
				require.That(t, ansi.StringWidth(row) <= w && !strings.Contains(row, "✗"), w, row)
				if w < 6 {
					require.That(t, btn.Width == 0, w, btn)
					continue
				}
				hover := btn.HoverRow(row, w-2, th)
				require.That(t, ansi.StringWidth(hover) == w && strings.HasSuffix(ansi.Strip(hover), " ✗ "), w, hover)
				require.That(t, strings.Contains(btn.HoverRow(row, w-1, th), paint("✗", th.Muted)), "hovering the padding highlighted delete")
				require.That(t, strings.Index(hover, "\x1b[29m") < strings.Index(hover, "✗") && strings.Contains(hover, paint("✗", th.Text)), hover)
				targets := btn.AppendTargets(nil, true)
				require.That(t, len(targets) == 1 && targets[0].ActionID == "remove" && targets[0].Label == "Delete task" && targets[0].X == w-2, targets)
			}
		}
	}
	a.Action = &view.DisplayAction{ID: "remove", Label: "Other"}
	_, btn := pluginActionRows("demo.tasks", a, 20, th, false)
	require.That(t, btn.DeleteActionID == "", "ambiguous delete target")
}

func TestPluginChecklistSidebarPadding(t *testing.T) {
	t.Parallel()
	th := testTheme()
	card := view.PluginCard{ID: "demo.tasks", Title: "TODO", Text: "✓ 中文", Blocks: []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{
		{Key: "a", Spans: []view.PluginSpan{{Text: "中文"}}, Action: &view.DisplayAction{ID: "a", Label: "Reopen"}, Checked: new(true)},
	}}}}
	ctx := SidebarContext{Plugins: []view.PluginCard{card}, PluginState: &DisplayState{}}
	const height = 24
	for _, tc := range []struct{ width, indent int }{{8, 0}, {9, 1}, {30, 1}} {
		start, inner := SidebarContentBounds(tc.width)
		ctx.LayoutPlugins(inner, height, th)
		y := SidebarGeometry(height, ctx).PluginStart
		ctx.PluginHoverX, ctx.PluginHoverY = -1, y
		rows, buttons := SidebarRowsWithButtons(nil, th, tc.width, height, ctx)
		row := rows[y]
		require.That(t, ansi.StringWidth(row) == tc.width && !strings.Contains(row, cardBackground(th)), row)
		require.That(t, strings.HasPrefix(ansi.Strip(row), strings.Repeat(" ", start+tc.indent)+"✓ 中"), row)
		require.That(t, len(buttons) == 1 && buttons[0].X == 0 && buttons[0].Width == inner, buttons)
		for _, x := range []int{0, tc.indent, inner - 1} {
			ctx.PluginHoverX = x
			hover := sidebarRows(nil, th, tc.width, height, ctx)[y]
			bg, _, reset := strings.Cut(hover, "\x1b[49m")
			require.That(t, strings.HasPrefix(hover, strings.Repeat(" ", start)+cardBackground(th)) && ansi.Strip(hover) == ansi.Strip(row), hover)
			require.That(t, reset && ansi.StringWidth(bg) == start+inner, hover)
		}
	}
	ctx.PluginState = nil
	start, inner := SidebarContentBounds(30)
	ctx.LayoutPlugins(inner, height, th)
	y := SidebarGeometry(height, ctx).PluginStart + 1
	rows, buttons := SidebarRowsWithButtons(nil, th, 30, height, ctx)
	require.That(t, len(buttons) == 0 && strings.HasPrefix(ansi.Strip(rows[y]), strings.Repeat(" ", start)+card.Text), rows[y])
}

func TestPluginBlockNestedSidebar(t *testing.T) {
	t.Parallel()
	th := testTheme()
	card := view.PluginCard{ID: "demo.list", Title: "Current", Text: "fallback", Blocks: []view.DisplayBlock{{Kind: "list"}}}
	ctx := SidebarContext{Plugins: []view.PluginCard{card}, PluginState: &DisplayState{}}
	ctx.LayoutPlugins(27, 24, th)
	require.That(t, SidebarGeometry(24, ctx).PluginCount == 0)
	card.Blocks[0] = view.DisplayBlock{Kind: "section", Label: "List", Blocks: []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{
		{Key: "a", Spans: []view.PluginSpan{{Text: "Nested"}}, Checked: new(false), Actions: []view.DisplayAction{{ID: "remove", Label: "Discard", Icon: "delete"}}},
	}}}}
	ctx.LayoutPlugins(27, 24, th)
	y := SidebarGeometry(24, ctx).PluginStart + 2
	ctx.PluginHoverX, ctx.PluginHoverY = 25, y
	rows, buttons := SidebarRowsWithButtons(nil, th, 30, 24, ctx)
	require.That(t, len(buttons) == 2 && buttons[0].Local() && buttons[1].ActionID == "remove", buttons)
	require.That(t, ansi.Cut(ansi.Strip(rows[y]), buttons[1].X+1, buttons[1].X+2) == "✗", rows[y])
}

func TestPluginRichActionRow(t *testing.T) {
	t.Parallel()
	row := view.DisplayRow{
		Spans: []view.PluginSpan{{Text: "Build"}}, Hint: []view.PluginSpan{{Text: "CI"}},
		Marker: []view.PluginSpan{{Text: "◆", Tone: "success"}}, MarkerLabel: "Running",
		Meta: []view.PluginSpan{{Text: "linux"}}, Timer: &view.DisplayTimer{StartedAt: 1000},
		Action: &view.DisplayAction{ID: "run", Label: "Run"},
	}
	for _, checked := range []*bool{nil, new(false), new(true)} {
		row.Checked = checked
		blocks := []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{row}}}
		for _, compact := range []bool{true, false} {
			page := (&DisplayState{}).Display(blocks, testTheme(), 48, "card", compact, time.Unix(13, 0))
			line := ansi.Strip(strings.Join(page.Lines, "\n"))
			require.That(t, strings.Contains(line, "◆") && strings.Contains(line, "Build") && strings.Contains(line, "CI") &&
				strings.Contains(line, "linux · 12s") && page.LiveSecond == 13, line, page.LiveSecond)
			require.That(t, len(page.Buttons) == 1 && page.Buttons[0].ActionID == "run", page.Buttons)
		}
	}
	row.Checked, row.Collapsed = new(true), true
	row.Marker = []view.PluginSpan{{Text: "[loading]"}}
	row.Blocks = []view.DisplayBlock{{Kind: "text", Text: "Hidden"}}
	card := view.PluginCard{ID: "jobs", Blocks: []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{row}}}}
	body := pluginWidgetBody(card, &DisplayState{}, 36, testTheme(), true, time.Unix(13, 0))
	lines := ansi.Strip(strings.Join(body.rows, "\n"))
	require.That(t, strings.Contains(lines, "") && strings.Contains(lines, "12s") && strings.Contains(lines, "✓"), lines)
	require.That(t, !strings.Contains(lines, "Hidden") && strings.Contains(lines, "[Run]"), lines)
	require.That(t, len(body.buttons) == 2 && body.buttons[0].Fold, body.buttons)
}

func TestPluginBlockSafeControls(t *testing.T) {
	t.Parallel()
	th := testTheme()
	now := time.Unix(100000, 0)
	const esc = "\x1b]0;EVIL\x07"
	blocks := []view.DisplayBlock{
		{Kind: "button", Action: &view.DisplayAction{ID: "open", Label: esc + "Open"}},
		{Kind: "meter", Label: esc + "Limit", Tone: "danger", Percent: new(0.0), ResetAt: now.Add(5 * time.Minute).UnixMilli()},
		{Kind: "table", Table: [][]string{{"Col", esc + "Price"}, {"1️⃣", "中文"}}},
		{Kind: "line", Spans: []view.PluginSpan{{Text: "\x1b]0;"}, {Text: "EVIL\x07safe"}}},
		{Kind: "tabs", Tabs: []view.DisplayTab{{Key: "a", Title: esc + "Title"}, {Key: "b", Title: "中文"}}},
	}
	state := &DisplayState{}
	for width := 1; width <= 40; width++ {
		page := state.Display(blocks, th, width, "demo", false, now)
		for _, line := range page.Lines {
			require.That(t, ansi.StringWidth(line) <= width && !strings.Contains(line, "EVIL"), width, line)
		}
		for _, btn := range page.Buttons {
			require.That(t, btn.Width > 0 && btn.X+btn.Width <= width && btn.Y < len(page.Lines) && !strings.Contains(btn.Label, "EVIL"), width, btn)
		}
		if width == 40 {
			require.That(t, page.Buttons[0].Label == "Open" && page.Buttons[0].Width == 6, page.Buttons)
			require.That(t, strings.Contains(page.Lines[1], paint("0%", th.Error)) && strings.Contains(page.Lines[1], "5m"), page.Lines[1])
		}
	}
}

func TestPluginInlineThemeAndLiteralText(t *testing.T) {
	t.Parallel()
	th := testTheme()
	th.CardBackground = "#123456"
	const literal = "<b>**中**</b> &amp; `x`"
	for tone, color := range map[string]string{
		"": th.Text, "default": th.Text, "muted": th.Muted, "accent": th.Accent,
		"success": th.Success, "warning": th.Warning, "danger": th.Error,
	} {
		got := pluginInline(literal, []view.PluginSpan{{Text: literal, Tone: tone}}, th)
		require.That(t, got == paint(literal, color), tone, got)
	}
	spans := []view.PluginSpan{
		{Text: "B", Bold: true}, {Text: "I", Italic: true}, {Text: "U", Underline: true},
		{Text: "S", Strike: true}, {Text: "中", Code: true}, {Text: "plain"},
	}
	got := pluginInline("BIUS中plain", spans, th)
	require.That(t, ansi.Strip(got) == "BIUS中plain" && strings.HasSuffix(got, paint("plain", th.Text)), got)
	for _, code := range []string{"1", "3", "4", "9", "48;2;18;52;86"} {
		require.That(t, strings.Contains(got, "\x1b["+code+";") || strings.Contains(got, ";"+code+"m"), code, got)
	}
	clip := ansi.Truncate(got, 6, "…")
	require.That(t, ansi.Strip(clip) == "BIUS…" && strings.HasSuffix(clip, "\x1b[m"), clip)
}

func TestPluginInlineRejectsWholeInvalidProjection(t *testing.T) {
	t.Parallel()
	th := testTheme()
	long := strings.Repeat("x", 8193)
	many := make([]view.PluginSpan, 65)
	for i := range many {
		many[i] = view.PluginSpan{Text: "x", Bold: true}
	}
	for _, tc := range []struct {
		text  string
		spans []view.PluginSpan
	}{
		{"", []view.PluginSpan{{Text: "injected", Bold: true}}},
		{"ok", []view.PluginSpan{{Text: "o", Bold: true}}},
		{"ok", []view.PluginSpan{{Text: "o", Bold: true}, {Text: "x"}}},
		{"ok", []view.PluginSpan{{Text: "ok", Bold: true}, {}}},
		{"ok", []view.PluginSpan{{Text: "o", Bold: true}, {Text: "k", Tone: "#ffffff"}}},
		{"o\x1b]52;c;EVIL\ak", []view.PluginSpan{{Text: "o\x1b]52;", Bold: true}, {Text: "c;EVIL\ak"}}},
		{"o\x1b[2Jk\u202e\x00", []view.PluginSpan{{Text: "o\x1b[2Jk\u202e\x00", Bold: true}}},
		{strings.Repeat("x", len(many)), many},
		{long, []view.PluginSpan{{Text: long, Tone: "success"}}},
	} {
		got := pluginInline(tc.text, tc.spans, th)
		require.That(t, got == pluginInline(tc.text, nil, th), tc.text, got)
		require.That(t, !strings.Contains(got, "EVIL") && !strings.Contains(got, "\x1b[2J") && !strings.ContainsAny(got, "\x00\u202e"), got)
	}
}

func TestPluginInlineCardWrapAndReset(t *testing.T) {
	t.Parallel()
	th := testTheme()
	c := view.PluginCard{Text: "中文测试\n 下行\tend", Spans: []view.PluginSpan{
		{Text: "中文测试\n", Tone: "success"}, {Text: " 下行\t", Tone: "warning"}, {Text: "end"},
	}}
	got := pluginInline(c.Text, c.Spans, th)
	want := paint("中文测试", th.Success) + "\n" + paint(" 下行 ", th.Warning) + paint("end", th.Text)
	require.That(t, got == want, got, want)
	body := pluginWidget(c, nil).body(Dashboard{}, 4, th)
	require.That(t, body.rows[0] == paint("中文", th.Success) && body.rows[1] == paint("测试", th.Success), body.rows)
	for _, row := range body.rows {
		require.That(t, ansi.StringWidth(row) <= 4 && strings.HasSuffix(row, "\x1b[m"), row)
	}
	ctx := SidebarContext{Plugins: []view.PluginCard{c}}
	y := SidebarGeometry(24, ctx).PluginStart
	rows := sidebarRows(nil, th, 30, 24, ctx)
	require.That(t, strings.Contains(rows[y+1], paint("中文测试", th.Success)) && strings.Contains(rows[y+2], paint(" 下行 ", th.Warning)), rows[y:y+3])
	const emoji = "👩‍💻"
	got = pluginInline(emoji+"x", []view.PluginSpan{{Text: "👩", Bold: true}, {Text: "‍💻x", Tone: "danger"}}, th)
	require.That(t, strings.Contains(got, emoji) && strings.HasSuffix(got, paint("x", th.Error)) && ansi.StringWidth(got) == 3, got)
}

func pluginInline(text string, spans []view.PluginSpan, th config.Theme) string {
	rows := strings.Split(Clean(text), "\n")
	return strings.Join(pluginInlineRows(text, spans, rows, th, false), "\n")
}
