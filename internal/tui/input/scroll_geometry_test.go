package input

import (
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"

	rw "github.com/mattn/go-runewidth"
	"github.com/yaocccc/mogu/internal/require"
)

func TestScrollGeometryMatchesTextarea(t *testing.T) {
	t.Parallel()
	cases := []string{
		"", "\n", "\n\n", "hello\n", "a  b   c", "12345678", "abcdefghijklmno",
		"界界 a界", "e\u0301\u0308e\u0301 \u0301", "♥️👩🏽‍💻🇨🇳 x", "a\t\u2003b\u00a0c",
		strings.Repeat("abc ", 30), strings.Repeat("界e\u0301👩‍💻 ", 20),
	}
	// Include mixed grapheme/word boundaries, especially widths narrower than
	// a wide rune, and exact-width trailing caret rows.
	rng := rand.New(rand.NewPCG(1, 2))
	alphabet := []rune("a界♥️👩🏽‍💻🇨🇳e\u0301 \t\n")
	randomCases := 20
	if os.Getenv("MOGU_STRESS") == "1" {
		randomCases = 60
	}
	for range randomCases {
		var text strings.Builder
		for range 30 {
			text.WriteRune(alphabet[rng.IntN(len(alphabet))])
		}
		cases = append(cases, text.String())
	}
	for style := range 3 {
		for _, width := range []int{1, 2, 3, 8, 17, 40} {
			for i, text := range cases {
				e := New()
				if style == 1 {
					e.Area.ShowLineNumbers = true
					e.Area.Prompt = "> "
				}
				if style == 2 {
					styles := e.Area.Styles()
					styles.Focused.Base = styles.Focused.Base.Padding(1, 2)
					styles.Blurred.Base = styles.Blurred.Base.Padding(1, 2)
					e.Area.SetStyles(styles)
				}
				e.Area.DynamicHeight = true
				e.SetValue(text)
				e.Area.SetWidth(width)
				_, total, _ := e.ScrollPosition()
				if total != e.Area.Height() {
					t.Fatalf("case=%d style=%d width=%d contentWidth=%d total=%d native=%d text=%q", i, style, width, e.Area.Width(), total, e.Area.Height(), e.Value())
				}
			}
		}
	}
}

func TestScrollClampsWrappedViewport(t *testing.T) {
	for _, tc := range []struct {
		width int
		text  string
	}{
		{1, strings.Repeat("中文a\n", 19)},
		{3, strings.Repeat("abc ", 45)},
		{4, strings.Repeat("👩🏽‍💻ab", 15)},
		{9, strings.Repeat("中e\u0301文", 26)},
		{32, strings.Repeat("中e\u0301文", 26)},
	} {
		e := editor()
		e.SetValue(tc.text)
		e.Resize(tc.width, 4)
		offset, total, _ := e.ScrollPosition()
		for _, delta := range []int{-3, -4, -1, -12, 10, 1, 500, -500, 1} {
			offset = min(max(0, offset+delta), max(0, total-e.Area.Height()))
			e.Scroll(delta)
			if got := e.Area.ScrollYOffset(); got != offset {
				t.Errorf("width %d delta %d: offset %d, want %d", tc.width, delta, got, offset)
				break
			}
			if !onGraphemeBoundary(&e) || e.Area.HasSelection() || e.Value() != tc.text {
				t.Fatalf("width %d delta %d: invalid caret or draft: %+v", tc.width, delta, e.snapshot())
			}
		}
	}
}

func TestScrollPastWideWordAndSpace(t *testing.T) {
	e := editor()
	e.SetValue("中𝟙x𝟙♥️x♥️ 🇨🇳🇨🇳\na\nb\nc")
	e.Resize(10, 1)
	e.Scroll(-100)
	// Narrow ♥ makes Bubbles add an unreachable blank row before the word+space.
	want := 0
	if rw.RuneWidth('♥') == 1 {
		want = 1
	}
	if got := e.Area.ScrollYOffset(); got != want || e.Area.Line() != 0 || e.Area.Column() != 7 {
		t.Fatalf("offset %d, caret %d:%d", got, e.Area.Line(), e.Area.Column())
	}
	_ = e.View()
}

func TestScrollGeometryDoesNotMutateEditor(t *testing.T) {
	e := New()
	e.Area.Focus()
	e.SetValue(strings.Repeat("界e\u0301 text\n", 20))
	e.Resize(17, 4)
	e.Scroll(-3)
	text, row, col := e.Value(), e.Area.Line(), e.Area.Column()
	offset, height, width := e.Area.ScrollYOffset(), e.Area.Height(), e.Area.Width()
	info := e.Area.LineInfo()
	cursor := *e.Area.Cursor()
	for range 3 {
		copy := e // View works with a shallow editor copy.
		gotOffset, total, browsing := copy.ScrollPosition()
		require.Thatf(t, gotOffset == offset && total > height && browsing, "bad scroll geometry: offset=%d total=%d browsing=%v", gotOffset, total, browsing)
	}
	require.That(t, e.Value() == text && e.Area.Line() == row && e.Area.Column() == col && e.Area.ScrollYOffset() == offset && e.Area.Height() == height && e.Area.Width() == width && e.Area.LineInfo() == info && *e.Area.Cursor() == cursor, "geometry query changed draft, cursor or viewport")
	e.SetValue("short")
	e.Resize(17, 4)
	if offset, total, browsing := e.ScrollPosition(); offset != 0 || total != 1 || browsing {
		t.Fatalf("stale geometry after draft replacement: %d %d %v", offset, total, browsing)
	}
}

func BenchmarkScrollPosition(b *testing.B) {
	for _, size := range []int{4096, 32768} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			e := New()
			e.SetValue(strings.Repeat("text ", size/5))
			e.Resize(76, 5)
			b.SetBytes(int64(len(e.Value())))
			b.ReportAllocs()
			for b.Loop() {
				_, total, _ := e.ScrollPosition()
				require.That(b, total >= 1, "missing visual lines")
			}
		})
	}
}

func BenchmarkWrappedLineCountCJK(b *testing.B) {
	for _, chars := range []int{500, 2000, 8000} {
		b.Run(fmt.Sprint(chars), func(b *testing.B) {
			text := strings.Repeat("中文性能优化测试字符串边界处理", chars/15+1)
			b.SetBytes(int64(len(text)))
			b.ReportAllocs()
			for b.Loop() {
				rows := wrappedLineCount(text, 76)
				require.That(b, rows > 1, "expected wrapped rows")
			}
		})
	}
}
