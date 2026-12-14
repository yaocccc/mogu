package render

import (
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func TestImageLinksFollowRenderedUnicodeGeometry(t *testing.T) {
	item := view.Item{ID: "u/0", Role: "user", Text: "你照这个图改 [image1]，然后参考这个图 [image2]", Images: []view.Image{{Data: "PRIVATE_ONE", MimeType: "image/png"}, {Data: "PRIVATE_TWO", MimeType: "image/jpeg"}}, MessageIndex: 2}
	for _, width := range []int{1, 8, 16, 30, 60, 100, 132} {
		items := []view.Item{{ID: "a", Role: "assistant", Text: "Earlier message", MessageIndex: 1}, item}
		opts := Options{Width: width, MessageCount: 2}
		doc := Transcript(items, testTheme(), opts)
		rows := strings.Split(doc.FullText(), "\n")
		checkWidth(t, doc.FullText(), width)
		for _, link := range doc.ImageLinks {
			require.Thatf(t, link.ItemID == item.ID && link.ImageIndex >= 0 && link.ImageIndex < 2 && link.Row >= 0 && link.Row < len(rows), "bad link %+v", link)
			want := []string{"[image1]", "[image2]"}[link.ImageIndex]
			if got := ansi.Strip(ansi.Cut(rows[link.Row], link.Start, link.End)); got != want {
				t.Fatalf("width %d: link %+v hits %q", width, link, got)
			}
			span, _ := doc.Span(link.Row)
			require.Thatf(t, span.Content && link.Start >= span.Start && link.End <= span.End, "link outside selectable body: %+v %+v", link, span)
			if !strings.Contains(rows[link.Row], paint(want, imageReferenceColor)) || strings.Contains(rows[link.Row], "\x1b[4m") {
				t.Fatal("reference must be blue without underline")
			}
		}
		if width >= 30 && len(doc.ImageLinks) != 2 {
			t.Fatalf("width %d: missing links: %q %+v", width, ansi.Strip(doc.FullText()), doc.ImageLinks)
		}
		require.That(t, !strings.Contains(doc.FullText(), "PRIVATE_") && !strings.Contains(doc.FullText(), "\x1b]8;"), "data or external OSC link leaked")
		require.That(t, len(doc.Blocks) == 2, "images became separate bubbles")
		var cache TranscriptCache
		for i := 0; i < 2; i++ {
			if got := cache.Transcript(items, testTheme(), opts); !equalDocuments(got, doc) {
				t.Fatalf("cached link offsets differ at width %d", width)
			}
		}
	}
}

// painted reports, per cell, whether background bg is active.
func painted(line, bg string) []bool {
	var cells []bool
	on := false
	var state byte
	for len(line) > 0 {
		seq, width, n, next := ansi.DecodeSequence(line, state, nil)
		line, state = line[n:], next
		if seq == bg {
			on = true
		} else if sgrResetsBackground(seq) {
			on = false
		}
		for range width {
			cells = append(cells, on)
		}
	}
	return cells
}

// Image references inside minimal user bubbles keep the bubble background
// on every cell, and their links still hit the blue reference text.
func TestImageReferencesKeepBubbleBackground(t *testing.T) {
	texts := []string{
		"[image1]，添加daemon，应该需要填的信息更多，例如目标、token、名称。",
		"对照 [image1] 和 [image2]，中文混排 mixed text [image1]",
		"换行测试 " + strings.Repeat("很长的内容 ", 12) + "[image2] 结尾",
	}
	images := []view.Image{{MimeType: "image/png"}, {MimeType: "image/png"}}
	for _, style := range []string{config.MessageStyle2, config.MessageStyle3} {
		theme := styledTheme(style)
		bg := messageBackground("user", theme)
		if style == config.MessageStyle3 {
			bg = cardBackground(theme)
		}
		for _, width := range []int{40, 100} {
			for _, text := range texts {
				items := []view.Item{{ID: "u", Role: "user", Text: text, Images: images}, {ID: "a", Role: "assistant", Text: "ok"}}
				doc := Transcript(items, theme, Options{Width: width, AssistantTitle: "M"})
				rows := strings.Split(doc.FullText(), "\n")
				var user Block
				for _, b := range doc.Blocks {
					if b.ID == "u" {
						user = b
					}
				}
				start, end := -1, -1 // bubble columns, from the title row
				for r := user.Start; r < user.End; r++ {
					if strings.TrimSpace(rows[r]) == "" {
						continue // the gap after the bubble
					}
					cells := painted(rows[r], bg)
					first := slices.Index(cells, true)
					last := len(cells) - 1
					for last >= 0 && !cells[last] {
						last--
					}
					if first < 0 {
						t.Fatalf("%s %d %q: unpainted row %q", style, width, text, rows[r])
					}
					if start < 0 {
						start, end = first, last
					}
					if first != start || last != end || slices.Contains(cells[first:last+1], false) {
						t.Fatalf("%s %d %q: background broken on row %d (%d-%d, want %d-%d): %q", style, width, text, r, first, last, start, end, rows[r])
					}
				}
				require.Thatf(t, len(doc.ImageLinks) != 0, "%s %d %q: no image links", style, width, text)
				for _, link := range doc.ImageLinks {
					want := []string{"[image1]", "[image2]"}[link.ImageIndex]
					row := rows[link.Row]
					if got := ansi.Strip(ansi.Cut(row, link.Start, link.End)); got != want {
						t.Fatalf("%s %d: link %+v hits %q", style, width, link, got)
					}
					if link.Start < start || link.End > end+1 || !strings.Contains(row, paint(want, imageReferenceColor)) {
						t.Fatalf("%s %d: link %+v outside bubble %d-%d or not blue: %q", style, width, link, start, end, row)
					}
				}
				var cache TranscriptCache
				if !equalDocuments(cache.Transcript(items, theme, Options{Width: width, AssistantTitle: "M"}), doc) {
					t.Fatalf("%s %d: cached document differs", style, width)
				}
			}
		}
	}
}

func TestImageReferenceColorPreservesTextAndRejectsInvalidIndices(t *testing.T) {
	original := paint("中文 [image1] [image2] [image0] [image999999999999999999999999]", "#123456")
	styled := StyleImageReferences(original, 1)
	require.That(t, ansi.Strip(styled) == ansi.Strip(original) && ansi.StringWidth(styled) == ansi.StringWidth(original), "link color changed geometry")
	if strings.Contains(styled, "\x1b[4m") || !strings.Contains(styled, paint("[image1]", imageReferenceColor)) || !strings.Contains(styled, "38;2;18;52;86") {
		t.Fatal("link color or surrounding foreground incorrect")
	}
	require.That(t, StyleImageReferences(original, 0) == original, "unstyled fake marker changed")
	item := view.Item{ID: "u", Role: "user", Text: "[image1] [image2] [image0] [image999999999999999999999999]"}
	if doc := Transcript([]view.Item{item}, testTheme(), Options{Width: 100}); len(doc.ImageLinks) != 0 {
		t.Fatal("plain text received image links")
	}
	item.Images = []view.Image{{Data: "one"}}
	var cache TranscriptCache
	doc := cache.Transcript([]view.Item{item}, testTheme(), Options{Width: 100})
	require.That(t, len(doc.ImageLinks) == 1 && doc.ImageLinks[0].ImageIndex == 0, "invalid references became links")
	item.Images = append(item.Images, view.Image{Data: "two"})
	doc = cache.Transcript([]view.Item{item}, testTheme(), Options{Width: 100})
	require.That(t, len(doc.ImageLinks) == 2, "cache missed new image reference")
	item.Images[0].Data = "replacement bytes"
	if got := cache.Transcript([]view.Item{item}, testTheme(), Options{Width: 100}); !equalDocuments(got, doc) {
		t.Fatal("image byte replacement unnecessarily changed display")
	}
}
