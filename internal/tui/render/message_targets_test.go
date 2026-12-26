package render

import (
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestTranscriptMessageTargets(t *testing.T) {
	t.Parallel()
	const site = "https://example.org/guide?q=42"
	const path = "internal/core/render/render.go:12:3"
	items := []view.Item{
		{ID: "u", Role: "user", Text: "前面🙂 [文档](" + site + ") and [file](my%20notes/README.md)"},
		{ID: "t", Role: "tool", ToolName: "read", Text: path},
		{ID: "a", Role: "assistant", Thinking: "not actionable: /hidden.go", Text: "Open `" + path + "` or ~/其它/文件.txt。"},
		{ID: "s", Role: "system", Text: "https://example.org/ignored"},
	}
	for _, width := range []int{17, 38, 90} {
		opts := Options{Width: width, ShowThinking: true, ExpandTools: true}
		d := Transcript(items, testTheme(), opts)
		var c TranscriptCache
		cached := c.Transcript(items, testTheme(), opts)
		require.Thatf(t, reflect.DeepEqual(cached.messageTargets, d.messageTargets), "cached offsets differ at %d", width)
		require.That(t, !strings.Contains(d.FullText(), "\x1b]8;"), "transcript delegated opening to terminal")
		rows := strings.Split(d.FullText(), "\n")
		displayed := map[string]string{}
		for _, hit := range d.messageTargets {
			line := ansi.Strip(rows[hit.row])
			displayed[hit.target] += ansi.Cut(line, hit.start, hit.end)
			span, _ := d.Span(hit.row)
			require.Thatf(t, span.Content && hit.start >= span.Start && hit.end <= span.End, "%+v outside body %+v", hit, span)
			for x := hit.start; x < hit.end; x++ {
				got, ok := d.MessageTargetAt(hit.row, x)
				require.Thatf(t, ok && got.Text == hit.target && !got.CopyOnly, "bad hit at %+v cell %d: %+v", hit, x, got)
			}
		}
		for target, want := range map[string]string{site: "文档" + site, "my notes/README.md": "file/my%20notes/README.md", path: path, "~/其它/文件.txt": "~/其它/文件.txt"} {
			got := displayed[target]
			require.Thatf(t, got == want, "width %d target %q: displayed %q, want %q", width, target, got, want)
		}
		require.Thatf(t, len(displayed) == 4, "unexpected hits: %+v", displayed)
		_, ok := d.MessageTargetAt(0, 0)
		require.That(t, !ok, "frame accepts hits")
	}
}

func TestMessageTargetsRespectHardBreaks(t *testing.T) {
	t.Parallel()
	const first, second = "src/main", "/file.go"
	const joined = first + second
	const split = first + "\n" + second
	for _, tc := range []struct {
		source     string
		rows, want []string
	}{
		{split + "\n\n" + joined, []string{first, second, "", joined}, []string{first, second, "", joined}},
		{split + "\n\n" + joined, []string{first, second, "", first, second}, []string{first, second, "", joined, joined}},
		{joined + "\n\n" + split, []string{first, second, "", first, second}, []string{joined, joined, "", first, second}},
		{"see\n" + joined + "\n\n" + split, []string{"see", joined, "", first, second}, []string{"", joined, "", first, second}},
	} {
		_, targets := messageRows(tc.source, tc.rows, nil)
		d := Document{messageTargets: targets}
		for y, want := range tc.want {
			for x := range tc.rows[y] {
				hit, ok := d.MessageTargetAt(y, x)
				require.Thatf(t, ok == (want != "") && hit.Text == want, "%q row %d cell %d: got %q, want %q", tc.source, y, x, hit.Text, want)
			}
		}
	}
}

func TestWrappedMessageTargetPrefersCompletePath(t *testing.T) {
	t.Parallel()
	const short = "src/main"
	const long = short + "/文件.go"
	rows := []string{short, "other.go", "", short, "/文件", ".go", "!", "", short, "/文件.go", "other.go"}
	_, targets := messageRows(short+"\nother.go\n\n"+long+"!\n\n"+long+"\nother.go", rows, nil)
	d := Document{messageTargets: targets}
	for y, want := range []string{short, "other.go", "", long, long, long, "", "", long, long, "other.go"} {
		for x := range ansi.StringWidth(rows[y]) {
			hit, ok := d.MessageTargetAt(y, x)
			require.Thatf(t, ok == (want != "") && hit.Text == want, "row %d cell %d: got %q, want %q", y, x, hit.Text, want)
		}
	}
}

func TestMessageTargetDisallowsTerminalCommands(t *testing.T) {
	t.Parallel()
	d := Transcript([]view.Item{{ID: "u", Role: "user", Text: "[no](javascript:alert) or \x1b]8;;https://example.org\aordinary label\x1b]8;;\a"}}, testTheme(), Options{Width: 80})
	require.That(t, len(d.messageTargets) == 0 && !strings.Contains(d.FullText(), "\x1b]8;"), "unsafe or source-provided OSC link survived")
}

// Framing must not split rows after block and link offsets are fixed.
func TestNarrowNoticeRowsKeepHitGeometry(t *testing.T) {
	t.Parallel()
	const path = "docs/guide.md"
	items := []view.Item{
		{ID: "t", Role: "thinking", Text: "why"},
		{ID: "a", Role: "assistant", Thinking: "more", Text: "see " + path, Error: true},
		{ID: "b", Role: "assistant", Text: "tail"},
	}
	for width := 8; width <= 34; width++ {
		d := Transcript(items, testTheme(), Options{Width: width, ShowThinking: true})
		rows := strings.Split(ansi.Strip(d.FullText()), "\n")
		displayed := ""
		for _, hit := range d.messageTargets {
			displayed += ansi.Cut(rows[hit.row], hit.start, hit.end)
		}
		require.Thatf(t, displayed == path, "width %d: target covers %q, want %q", width, displayed, path)
		require.Thatf(t, len(d.Blocks) == 3 && d.Blocks[0].Start == 1 && d.Blocks[2].End == len(rows)-1, "width %d: blocks %+v do not fill the %d-row bubble", width, d.Blocks, len(rows))
		for i, want := range []string{"thinkingwhy", "thinkingmoresee" + path + "Responseendedwithanerror", "tail"} {
			b := d.Blocks[i]
			if i > 0 && b.Start != d.Blocks[i-1].End {
				t.Fatalf("width %d: block %s starts at %d after %d", width, b.ID, b.Start, d.Blocks[i-1].End)
			}
			got := ""
			for y := b.Start; y < b.End; y++ {
				span, _ := d.Span(y)
				got += strings.Join(strings.Fields(ansi.Cut(rows[y], span.Start, span.End)), "")
			}
			require.Thatf(t, got == want, "width %d: block %s covers %q, want %q", width, b.ID, got, want)
		}
	}
}

func TestTranscriptContentSpansExcludeOnlyOuterFrame(t *testing.T) {
	t.Parallel()
	body := []string{"  │ genuine box text │", "", "    界é👩‍💻"}
	for _, tc := range []struct {
		kind  string
		right bool
	}{{"user", true}, {"assistant", false}} {
		rows, spans := framedContent(body, nil, tc.kind, 40, tc.kind, tc.right, 60, testTheme())
		require.Thatf(t, len(rows) == len(spans), "%s: rows=%d spans=%d", tc.kind, len(rows), len(spans))
		require.Thatf(t, !spans[0].Content && !spans[len(spans)-1].Content, "%s: outer frame marked as content", tc.kind)
		var selected []string
		for i, span := range spans {
			if !span.Content {
				continue
			}
			selected = append(selected, ansi.Cut(ansi.Strip(rows[i]), span.Start, span.End))
		}
		require.Thatf(t, reflect.DeepEqual(selected, body), "%s: content=%q want=%q", tc.kind, selected, body)
		if tc.right {
			require.That(t, spans[1].Start > 2, "right-aligned user padding not represented")
		}
	}
}

func TestTranscriptCachePreservesContentSpans(t *testing.T) {
	t.Parallel()
	var cache TranscriptCache
	items := []view.Item{{ID: "u", Role: "user", Text: "hello"}, {ID: "a", Role: "assistant", Text: "world"}}
	opts := Options{Width: 60}
	for i := 0; i < 2; i++ {
		got := cache.Transcript(items, testTheme(), opts)
		want := Transcript(items, testTheme(), opts)
		require.Thatf(t, reflect.DeepEqual(allSpans(got), allSpans(want)), "cached spans differ: %+v / %+v", allSpans(got), allSpans(want))
	}
}

func allSpans(d Document) []ContentSpan {
	var out []ContentSpan
	for i := 0; i < d.LineCount(); i++ {
		if v, ok := d.Span(i); ok {
			out = append(out, v)
		}
	}
	return out
}
