package render

import (
	"encoding/json"
	"fmt"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
	"strings"
	"testing"
)

// The daemon normalizes both Pi's partial JSON and full-message events into
// ItemsPatch on the wire. The preview must update without stale cache hits.
func TestWriteStreamingPreview(t *testing.T) {
	var state proto.Snapshot
	var cache TranscriptCache
	opts := Options{Width: 100, ExpandTools: true}
	render := func(path, source string, done bool) string {
		t.Helper()
		args, _ := json.Marshal(map[string]string{"path": path, "content": source})
		item := view.Item{ID: "stream", Role: "tool", ToolName: "write", Running: !done, HasResult: done, Arguments: args}
		require.NoError(t, state.Apply(proto.Patch{Revision: state.Revision + 1, Items: &proto.ItemsPatch{Items: []view.Item{item}}}))
		return ansi.Strip(assertCachedTranscript(t, &cache, state.Items, testTheme(), opts).FullText())
	}
	mustContainVisual(t, render("", "", false), "writing (awaiting path)", "╭─ write")
	source := ""
	for i := 1; i <= 15; i++ {
		source += fmt.Sprintf("stream-line-%02d\n", i)
		text := render("stream.txt", source, false)
		mustContainVisual(t, text, "writing stream.txt", fmt.Sprintf("%d │ stream-line-%02d", i, i))
		require.That(t, !strings.Contains(text, "written") && (i <= 10 || !strings.Contains(text, "stream-line-01")), text)
	}
	mustContainVisual(t, render("stream.txt", source, false), "5 earlier lines hidden", "6 │ stream-line-06")
	mustContainVisual(t, render("final.txt", "final authoritative content", false), "writing final.txt", "final authoritative content")
	text := render("final.txt", "final authoritative content", true)
	mustContainVisual(t, text, "written final.txt")
	require.That(t, !strings.Contains(text, "writing "), text)
}
