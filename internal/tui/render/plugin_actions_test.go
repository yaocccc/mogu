package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPluginChecklistStyleAndProgress(t *testing.T) {
	theme := testTheme()
	theme.Dim = "#667788"
	card := view.PluginCard{ID: "demo.tasks", Title: "TODO", Checklist: true, Text: "No tasks"}
	header := func(want string) {
		t.Helper()
		w := pluginWidget(card, true)
		for _, th := range []config.Theme{theme, zhTheme()} {
			rows := w.header(38, th)
			require.That(t, len(rows) == 1)
			plain := ansi.Strip(rows[0])
			require.That(t, strings.HasPrefix(plain, "☑ TODO ") && strings.HasSuffix(plain, want) && ansi.StringWidth(plain) == 38, plain)
		}
	}
	header("0/0")
	card.Actions = []view.PluginAction{
		{ID: "a", Text: "在首页显示", Label: "Completed", Checked: new(true)},
		{ID: "b", Text: "在侧栏显示", Label: "Completed", Checked: new(true)},
		{ID: "c", Text: "手动管理跨会话共享的任务清单", Label: "Mark complete", Checked: new(false)},
	}
	header("2/3")
	w := pluginWidget(card, true)
	body := w.body(Dashboard{}, 38, theme)
	require.That(t, len(body.rows) == 3 && len(body.buttons) == 1 && body.buttons[0].ActionID == "c" && body.buttons[0].Y == 2, body)
	for _, compact := range []bool{true, false} {
		for i, a := range card.Actions {
			rows, btn := pluginActionRows(card.ID, a, 38, theme, compact)
			if i < 2 {
				want := paint("✓", "#6fcf94") + " \x1b[9m" + paint(a.Text, theme.Dim) + "\x1b[29m"
				require.That(t, rows[0] == want && btn.Width == 0, rows)
			} else {
				require.That(t, rows[0] == paint("☐", theme.Dim)+" "+paint(a.Text, theme.Text) && btn.X == 0 && btn.Width == 38, rows, btn)
			}
		}
	}
	card.Actions[2].Checked = new(true)
	header("3/3")
	finished := pluginWidget(card, true).body(Dashboard{}, 9, theme)
	require.That(t, len(finished.rows) > 3 && len(finished.buttons) == 0)
	for _, line := range finished.rows {
		require.That(t, strings.Contains(line, "\x1b[9m") && strings.HasSuffix(line, "\x1b[29m") && ansi.StringWidth(line) <= 9, line)
	}
	card.Actions[2].CanUncheck = true
	active := pluginWidget(card, true).body(Dashboard{}, 9, theme)
	require.That(t, len(active.buttons) > 1, "wrapped completed task should be clickable on every line")
	for _, b := range active.buttons {
		require.That(t, b.ActionID == "c" && b.X == 0 && b.Width == 9 && active.rows[b.Y] == finished.rows[b.Y], b)
	}
	// A malformed mixed list cannot produce a count or an actionable row.
	card.Actions[0].Checked = nil
	bad := pluginWidget(card, true)
	require.That(t, bad.scope == "" && len(bad.body(Dashboard{}, 40, theme).buttons) == 0)
	card.Checklist = false
	require.That(t, pluginWidget(card, true).scope == "", "ordinary buttons gained progress")
	card.Actions[0].CanUncheck = true
	require.That(t, InteractiveRows(card, true) == nil, "canUncheck accepted on an ordinary button")
}

func TestPluginInlineActionGeometry(t *testing.T) {
	th := testTheme()
	th.Dim, th.CardBackground = "#112233", "#123456"
	a := view.PluginAction{ID: "task", Text: "  中文  任务列表", Label: "Go", Spans: []view.PluginSpan{
		{Text: "  中文 ", Bold: true, Tone: "danger"}, {Text: " 任务列表", Italic: true, Code: true},
	}}
	for _, checked := range []*bool{nil, new(false), new(true)} {
		a.Checked = checked
		if checked != nil {
			a.CanUncheck, a.DeleteActionID = true, "delete"
		}
		plain := a
		plain.Spans = nil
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
	th := testTheme()
	a := view.PluginAction{ID: "toggle", DeleteActionID: "remove", Text: "完成项目", Label: "Done", Checked: new(true)}
	c := view.PluginCard{ID: "demo.tasks", Checklist: true, Actions: []view.PluginAction{a}}
	for w := 1; w <= 52; w++ {
		for _, compact := range []bool{false, true} {
			rows, btn := pluginCheckRows(c.ID, a, w, th, compact)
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
				require.That(t, len(targets) == 1 && targets[0].ActionID == "remove" && targets[0].X == w-2, targets)
			}
		}
	}
	c.Actions[0].Checked = nil
	c.Checklist = false
	require.That(t, InteractiveRows(c, true) == nil, "accepted delete on a non-checkbox row")
	c.Actions[0] = a
	c.Actions[0].DeleteActionID = a.ID
	require.That(t, InteractiveRows(c, true) == nil, "ambiguous delete target")
}

func TestPluginChecklistSidebarPadding(t *testing.T) {
	th := testTheme()
	card := view.PluginCard{ID: "demo.tasks", Title: "TODO", Checklist: true, Text: "✓ 中文", Actions: []view.PluginAction{
		{ID: "a", Text: "中文", Label: "Reopen", Checked: new(true), CanUncheck: true},
	}}
	ctx := SidebarContext{OnLeft: true, Plugins: []view.PluginCard{card}, PluginActions: true}
	const height = 24
	y := SidebarGeometry(height, ctx).PluginStart
	for _, tc := range []struct{ width, indent int }{{8, 0}, {9, 1}, {30, 1}} {
		start, inner := SidebarContentBounds(tc.width, true)
		ctx.PluginHoverX, ctx.PluginHoverY = -1, y
		rows, buttons := SidebarRowsWithButtons(nil, th, tc.width, height, ctx)
		row := rows[y]
		require.That(t, ansi.StringWidth(row) == tc.width && !strings.Contains(row, cardBackground(th)), row)
		require.That(t, strings.HasPrefix(ansi.Strip(row), strings.Repeat(" ", start+tc.indent)+"✓ 中"), row)
		require.That(t, len(buttons) == 1 && buttons[0].X == 0 && buttons[0].Width == inner, buttons)
		for _, x := range []int{0, tc.indent, inner - 1} {
			ctx.PluginHoverX = x
			hover := SidebarRows(nil, th, tc.width, height, ctx)[y]
			bg, _, reset := strings.Cut(hover, "\x1b[49m")
			require.That(t, strings.HasPrefix(hover, strings.Repeat(" ", start)+cardBackground(th)) && ansi.Strip(hover) == ansi.Strip(row), hover)
			require.That(t, reset && ansi.StringWidth(bg) == start+inner, hover)
		}
	}
	ctx.PluginActions = false
	rows, buttons := SidebarRowsWithButtons(nil, th, 30, height, ctx)
	require.That(t, len(buttons) == 0 && strings.HasPrefix(ansi.Strip(rows[y]), "  ✓ 中文"), rows[y])
}

func TestPluginInlineThemeAndLiteralText(t *testing.T) {
	th := testTheme()
	th.CardBackground = "#123456"
	const literal = "<b>**中**</b> &amp; `x`"
	for tone, color := range map[string]string{
		"": th.Text, "default": th.Text, "muted": th.Muted, "accent": th.Accent,
		"success": th.Success, "warning": th.Warning, "danger": th.Error,
	} {
		got := PluginInline(literal, []view.PluginSpan{{Text: literal, Tone: tone}}, th)
		require.That(t, got == paint(literal, color), tone, got)
	}
	spans := []view.PluginSpan{
		{Text: "B", Bold: true}, {Text: "I", Italic: true}, {Text: "U", Underline: true},
		{Text: "S", Strike: true}, {Text: "中", Code: true}, {Text: "plain"},
	}
	got := PluginInline("BIUS中plain", spans, th)
	require.That(t, ansi.Strip(got) == "BIUS中plain" && strings.HasSuffix(got, paint("plain", th.Text)), got)
	for _, code := range []string{"1", "3", "4", "9", "48;2;18;52;86"} {
		require.That(t, strings.Contains(got, "\x1b["+code+";") || strings.Contains(got, ";"+code+"m"), code, got)
	}
	clip := ansi.Truncate(got, 6, "…")
	require.That(t, ansi.Strip(clip) == "BIUS…" && strings.HasSuffix(clip, "\x1b[m"), clip)
}

func TestPluginInlineRejectsWholeInvalidProjection(t *testing.T) {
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
		got := PluginInline(tc.text, tc.spans, th)
		require.That(t, got == PluginInline(tc.text, nil, th), tc.text, got)
		require.That(t, !strings.Contains(got, "EVIL") && !strings.Contains(got, "\x1b[2J") && !strings.ContainsAny(got, "\x00\u202e"), got)
	}
}

func TestPluginInlineCardWrapAndReset(t *testing.T) {
	th := testTheme()
	c := view.PluginCard{Text: "中文测试\n 下行\tend", Spans: []view.PluginSpan{
		{Text: "中文测试\n", Tone: "success"}, {Text: " 下行\t", Tone: "warning"}, {Text: "end"},
	}}
	got := PluginInline(c.Text, c.Spans, th)
	want := paint("中文测试", th.Success) + "\n" + paint(" 下行 ", th.Warning) + paint("end", th.Text)
	require.That(t, got == want, got, want)
	body := pluginWidgetBody(c, nil, 4, th)
	require.That(t, body.rows[0] == paint("中文", th.Success) && body.rows[1] == paint("测试", th.Success), body.rows)
	for _, row := range body.rows {
		require.That(t, ansi.StringWidth(row) <= 4 && strings.HasSuffix(row, "\x1b[m"), row)
	}
	ctx := SidebarContext{Plugins: []view.PluginCard{c}}
	y := SidebarGeometry(24, ctx).PluginStart
	rows := SidebarRows(nil, th, 30, 24, ctx)
	require.That(t, strings.Contains(rows[y+1], paint("中文测试", th.Success)) && strings.Contains(rows[y+2], paint(" 下行 ", th.Warning)), rows[y:y+3])
	const emoji = "👩‍💻"
	got = PluginInline(emoji+"x", []view.PluginSpan{{Text: "👩", Bold: true}, {Text: "‍💻x", Tone: "danger"}}, th)
	require.That(t, strings.Contains(got, emoji) && strings.HasSuffix(got, paint("x", th.Error)) && ansi.StringWidth(got) == 3, got)
}
