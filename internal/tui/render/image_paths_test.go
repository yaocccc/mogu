package render

import (
	"maps"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestAssistantImagePathContext(t *testing.T) {
	body := "请打开./out/test.JpEg查看，图片在/tmp/示例.gif。查看foo.webp，截图2026.png！\n\n" +
		"结果是`./dir/a b.jpg`，请看 [远端.png](https://example.org/b.gif) \n\n```sh\ncat demo.jpg\n```"
	d := Transcript([]view.Item{{ID: "a", Role: "assistant", Text: body}}, testTheme(), Options{Width: 96})
	shown := visibleImagePaths(t, d)
	want := map[string]string{
		"out/test.JpEg": "./out/test.JpEg", "/tmp/示例.gif": "/tmp/示例.gif",
		"foo.webp": "foo.webp", "截图2026.png": "截图2026.png", "dir/a b.jpg": "./dir/a b.jpg",
	}
	require.Thatf(t, maps.Equal(shown, want), "bad paths: %v\n%s", shown, ansi.Strip(d.FullText()))
}

func TestAssistantImagePathCells(t *testing.T) {
	const long = "目录/长文件夹/照片.JpEG"
	items := []view.Item{
		{ID: "u", Role: "user", Text: "user.png"},
		{ID: "a", Role: "assistant", Text: "中文 " + long + "\n\n`/tmp/test.gif` [链接](out/a%20b.jpg) ![预览](./pic.webp) ![](extra.png)\n\nhttps://example.org/no.png README.md ../hidden.jpg"},
	}
	for _, w := range []int{19, 90} {
		var c TranscriptCache
		opts := Options{Width: w}
		for range 2 {
			d := c.Transcript(items, testTheme(), opts)
			shown := visibleImagePaths(t, d)
			require.Thatf(t, len(shown) == 5 && shown["extra.png"] != "" && shown[long] == long &&
				shown["pic.webp"] != "" && shown["/tmp/test.gif"] == "/tmp/test.gif" &&
				strings.Contains(shown["out/a b.jpg"], "链接"), "%d: %v\n%s", w, shown, ansi.Strip(d.FullText()))
		}
	}
}

// Reconstruct the visible label from public cell hits, including both cells
// of each wide character. No frame, padding or adjacent prose should be linked.
func visibleImagePaths(t *testing.T, d Document) map[string]string {
	t.Helper()
	shown := map[string]string{}
	for y, row := range strings.Split(ansi.Strip(d.FullText()), "\n") {
		for x := 0; x < ansi.StringWidth(row); x++ {
			a, ok := d.MessageTargetAt(y, x)
			if !ok || a.ImagePath == "" {
				continue
			}
			require.That(t, a.Start == x && a.End > x)
			for cell := x; cell < a.End; cell++ {
				hit, ok := d.MessageTargetAt(y, cell)
				require.That(t, ok && hit == a)
			}
			shown[a.ImagePath] += ansi.Cut(row, x, a.End)
			x = a.End - 1
		}
	}
	return shown
}
