package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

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
