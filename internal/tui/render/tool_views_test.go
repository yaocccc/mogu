package render

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/extensionapi"
	"github.com/yaocccc/mogu/internal/view"
)

func TestTranscriptProviderIdentityInvalidatesCache(t *testing.T) {
	makeProvider := func(marker string) *ToolViews {
		return &ToolViews{
			Layout: func(_ extensionapi.CardHost, item view.Item, _ config.Theme, _ extensionapi.CardOptions, _ int) ([]string, []extensionapi.Block, bool) {
				return []string{marker}, []extensionapi.Block{{ID: item.ID, Role: item.Role, Start: 0, End: 1}}, true
			}}
	}
	items := []view.Item{{ID: "tool", Role: "tool", ToolName: "sample", HasResult: true, Text: "GENERIC_RESULT"}}
	opts := Options{Width: 80, ExpandTools: true, Tools: makeProvider("PROVIDER_ONE")}
	var cache TranscriptCache
	first := cache.Transcript(items, testTheme(), opts)
	if !strings.Contains(first.FullText(), "PROVIDER_ONE") {
		t.Fatal(first.FullText())
	}
	opts.Tools = makeProvider("PROVIDER_TWO")
	second := cache.Transcript(items, testTheme(), opts)
	if strings.Contains(second.FullText(), "PROVIDER_ONE") || !strings.Contains(second.FullText(), "PROVIDER_TWO") {
		t.Fatal(second.FullText())
	}
	opts.Tools = nil
	fallback := cache.Transcript(items, testTheme(), opts)
	if strings.Contains(fallback.FullText(), "PROVIDER_") || !strings.Contains(fallback.FullText(), "GENERIC_RESULT") {
		t.Fatal(fallback.FullText())
	}
}

func TestEmptyToolProviderPreservesGenericFallback(t *testing.T) {
	item := view.Item{ID: "tool", Role: "tool", ToolName: "sample", HasResult: true, Text: "GENERIC_RESULT"}
	opts := Options{Width: 80, ExpandTools: true}
	plain := Transcript([]view.Item{item}, testTheme(), opts)
	opts.Tools = &ToolViews{}
	if got := Transcript([]view.Item{item}, testTheme(), opts); got.FullText() != plain.FullText() {
		t.Fatalf("empty provider changed transcript: %s", got.FullText())
	}
	if got, want := strings.Join(ToolResultRows(item, testTheme(), 80, &ToolViews{}), "\n"), strings.Join(ToolResultRows(item, testTheme(), 80), "\n"); got != want {
		t.Fatalf("empty provider changed detail: %s", got)
	}
}
