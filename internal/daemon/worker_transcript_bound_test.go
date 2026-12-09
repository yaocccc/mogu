package daemon

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/view"
)

// Replies stay below the bound by dropping the oldest items; a single huge
// item keeps its tail.
func TestBoundTranscriptItems(t *testing.T) {
	var items []view.Item
	for i := range 20 {
		items = append(items, view.Item{ID: string(rune('a' + i)), Text: strings.Repeat("x", 1<<20)})
	}
	kept, omitted := boundItems(items, workerTranscriptBytes)
	b, _ := json.Marshal(kept)
	if omitted == 0 || omitted+len(kept) != 20 || kept[len(kept)-1].ID != "t" || len(b) > workerTranscriptBytes {
		t.Fatalf("kept %d omitted %d size %d", len(kept), omitted, len(b))
	}
	huge := []view.Item{{ID: "h", Text: strings.Repeat("中", 4<<20), Details: json.RawMessage(`"` + strings.Repeat("d", 4<<20) + `"`)}}
	kept, omitted = boundItems(huge, workerTranscriptBytes)
	b, _ = json.Marshal(kept)
	if omitted != 0 || len(kept) != 1 || len(b) > workerTranscriptBytes || !utf8.ValidString(kept[0].Text) || kept[0].Details != nil {
		t.Fatalf("huge: omitted %d size %d", omitted, len(b))
	}
	if kept, omitted := boundItems(nil, 10); kept != nil || omitted != 0 {
		t.Fatal(kept, omitted)
	}
}
