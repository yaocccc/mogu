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

func TestPluginChecklistStyle(t *testing.T) {
	theme := testTheme()
	theme.Dim = "#667788"
	state := &DisplayState{}
	rows := []view.DisplayRow{
		{Key: "a", Spans: []view.PluginSpan{{Text: "在列表显示"}}, Checked: new(true)},
		{Key: "b", Spans: []view.PluginSpan{{Text: "检查已完成"}}, Checked: new(true)},
		{Key: "c", Spans: []view.PluginSpan{{Text: "只读检查项"}}, Checked: new(false)},
	}
	page := state.Display([]view.DisplayBlock{{Kind: "list", Key: "tasks", Rows: rows}}, theme, 38, "panel", false, time.Time{})
	require.That(t, len(page.Lines) == 3 && len(page.Buttons) == 0, page)
	for _, compact := range []bool{true, false} {
		for i, a := range rows {
			got := checkedTaskRows(a, 38, theme, compact)
			if i < 2 {
				want := paint("✓", "#6fcf94") + " \x1b[9m" + paint(a.Spans[0].Text, theme.Dim) + "\x1b[29m"
				require.That(t, got[0] == want, got)
			} else {
				require.That(t, got[0] == paint("☐", theme.Dim)+" "+paint(a.Spans[0].Text, theme.Text), got)
			}
		}
	}
	rows[2].Checked = new(true)
	finished := state.Display([]view.DisplayBlock{{Kind: "list", Key: "tasks", Rows: rows}}, theme, 9, "panel", true, time.Time{})
	require.That(t, len(finished.Lines) == 3 && len(finished.Buttons) == 0)
	for _, line := range finished.Lines {
		require.That(t, strings.Contains(line, "\x1b[9m") && strings.HasSuffix(line, "\x1b[29m") && ansi.StringWidth(line) <= 9, line)
	}
}

func TestPluginCheckedRowGeometry(t *testing.T) {
	th := testTheme()
	th.Dim, th.CardBackground = "#112233", "#123456"
	a := view.DisplayRow{Spans: []view.PluginSpan{
		{Text: "  中文 ", Bold: true, Tone: "danger"}, {Text: " 任务列表", Italic: true, Code: true},
	}}
	for _, checked := range []bool{false, true} {
		a.Checked = new(checked)
		plain := a
		plain.Spans = []view.PluginSpan{{Text: spanText(a.Spans)}}
		for _, compact := range []bool{false, true} {
			for w := 1; w <= 28; w++ {
				rows := checkedTaskRows(a, w, th, compact)
				want := checkedTaskRows(plain, w, th, compact)
				require.That(t, len(rows) == len(want), w, rows, want)
				for i, row := range rows {
					require.That(t, ansi.Strip(row) == ansi.Strip(want[i]) && ansi.StringWidth(row) <= w, w, row, want[i])
				}
			}
		}
		const w = 28
		row := checkedTaskRows(a, w, th, false)[0]
		require.That(t, strings.Contains(row, "\x1b[1;") && strings.Contains(row, "\x1b[3;") && strings.Contains(row, "48;2;18;52;86"), row)
		if checked {
			require.That(t, strings.HasPrefix(row, paint("✓", taskCheckColor(th))+" ") && strings.Count(row, "38;2;17;34;51") == 2, row)
			require.That(t, strings.Count(row, "\x1b[9m") == 2 && strings.Count(row, "\x1b[29m") == 2, row)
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

func TestPluginRichCheckedRow(t *testing.T) {
	row := view.DisplayRow{
		Spans: []view.PluginSpan{{Text: "Build"}}, Hint: []view.PluginSpan{{Text: "CI"}},
		Marker: []view.PluginSpan{{Text: "◆", Tone: "success"}}, MarkerLabel: "Running",
		Meta: []view.PluginSpan{{Text: "linux"}}, Timer: &view.DisplayTimer{StartedAt: 1000},
	}
	for _, checked := range []*bool{nil, new(false), new(true)} {
		row.Checked = checked
		blocks := []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{row}}}
		for _, compact := range []bool{true, false} {
			page := (&DisplayState{}).Display(blocks, testTheme(), 48, "card", compact, time.Unix(13, 0))
			line := ansi.Strip(strings.Join(page.Lines, "\n"))
			require.That(t, strings.Contains(line, "◆") && strings.Contains(line, "Build") && strings.Contains(line, "CI") &&
				strings.Contains(line, "linux · 12s") && page.LiveSecond == 13 && len(page.Buttons) == 0, line, page.LiveSecond, page.Buttons)
		}
	}
	row.Checked, row.Collapsed = new(true), true
	row.Marker = []view.PluginSpan{{Text: "[loading]"}}
	row.Blocks = []view.DisplayBlock{{Kind: "text", Text: "Hidden"}}
	blocks := []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{row}}}
	page := (&DisplayState{}).Display(blocks, testTheme(), 36, "jobs", false, time.Unix(13, 0))
	lines := ansi.Strip(strings.Join(page.Lines, "\n"))
	require.That(t, strings.Contains(lines, "") && strings.Contains(lines, "12s") && strings.Contains(lines, "✓"), lines)
	require.That(t, !strings.Contains(lines, "Hidden"), lines)
	require.That(t, len(page.Buttons) == 1 && page.Buttons[0].Fold, page.Buttons)
}

func TestPluginBlockSafeControls(t *testing.T) {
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
			require.That(t, btn.Tab != "" && btn.Width > 0 && btn.X+btn.Width <= width && btn.Y < len(page.Lines), width, btn)
		}
		if width == 40 {
			require.That(t, strings.Contains(ansi.Strip(page.Lines[0]), "[Open]"), page.Lines[0])
			require.That(t, len(page.Buttons) == 2, page.Buttons)
			for i, want := range []string{"[Title]", "[中文]"} {
				btn := page.Buttons[i]
				got := ansi.Cut(ansi.Strip(page.Lines[btn.Y]), btn.X, btn.X+btn.Width)
				require.That(t, got == want, got)
			}
			require.That(t, strings.Contains(page.Lines[1], paint("0%", th.Error)) && strings.Contains(page.Lines[1], "5m"), page.Lines[1])
		}
	}
}

func TestPluginInlineThemeAndLiteralText(t *testing.T) {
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
	th := testTheme()
	text := "中文测试\n 下行\tend"
	spans := []view.PluginSpan{
		{Text: "中文测试\n", Tone: "success"}, {Text: " 下行\t", Tone: "warning"}, {Text: "end"},
	}
	got := pluginInline(text, spans, th)
	want := paint("中文测试", th.Success) + "\n" + paint(" 下行 ", th.Warning) + paint("end", th.Text)
	require.That(t, got == want, got, want)
	const emoji = "👩‍💻"
	got = pluginInline(emoji+"x", []view.PluginSpan{{Text: "👩", Bold: true}, {Text: "‍💻x", Tone: "danger"}}, th)
	require.That(t, strings.Contains(got, emoji) && strings.HasSuffix(got, paint("x", th.Error)) && ansi.StringWidth(got) == 3, got)
}

func pluginInline(text string, spans []view.PluginSpan, th config.Theme) string {
	rows := strings.Split(Clean(text), "\n")
	return strings.Join(pluginInlineRows(text, spans, rows, th, false), "\n")
}
