package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func TestQueuedBubble(t *testing.T) {
	for _, width := range []int{1, 8, 20, 80} {
		rows := Queued([]string{"first message", "second message"}, "alt+up", width, 9, config.Theme{Language: i18n.Chinese})
		plain := ansi.Strip(strings.Join(rows, "\n"))
		if len(rows) > 9 {
			t.Fatalf("queue exceeded height: %d", len(rows))
		}
		for _, row := range rows {
			if ansi.StringWidth(row) > width {
				t.Fatalf("width %d overflow: %q", width, row)
			}
		}
		if width == 80 {
			for _, want := range []string{"你 · 排队中", "first message", "second message", "alt+up"} {
				if !strings.Contains(plain, want) {
					t.Fatalf("missing %q: %s", want, plain)
				}
			}
			if strings.Count(plain, "你 · 排队中") != 1 {
				t.Fatal("messages should share a bubble")
			}
		}
	}
	if rows := Queued(nil, "alt+up", 80, 9, config.Theme{}); len(rows) != 0 {
		t.Fatal("empty queue should be hidden")
	}
	rows := Queued([]string{strings.Repeat("line\n", 100), "last"}, "alt+up", 80, 6, config.Theme{})
	if len(rows) > 6 || !strings.Contains(ansi.Strip(strings.Join(rows, "\n")), "…") {
		t.Fatal("long queues should be compressed")
	}
}

func TestQueueEntryLayout(t *testing.T) {
	entries := []QueueEntry{
		{Text: "A " + strings.Repeat("长", 1024), Detail: "codex · m"},
		{Text: "B second", Detail: "codex · m"},
	}
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2, config.MessageStyle3} {
		for _, w := range []int{1, 8, 20, 50, 80} {
			for _, limit := range []int{4, 6, 9} {
				rows := QueuedInputs(entries, "alt+up · edit first", w, limit, styledTheme(style))
				if len(rows) > limit {
					t.Fatalf("style %s width %d height %d: got %d rows", style, w, limit, len(rows))
				}
				text := strings.Join(rows, "\n")
				checkWidth(t, text, w)
				if limit >= 6 && w >= 50 {
					mustHave(t, ansi.Strip(text), "A ", "B second", "alt+up")
				}
			}
		}
	}
}
