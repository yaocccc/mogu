package sessionview

import (
	"encoding/json"
	"testing"
)

func TestSnapshotsDoNotShareAnnotations(t *testing.T) {
	var first State
	entries := []Entry{{Type: "custom", CustomType: "sol-pi-online-context-metrics-v1", Data: json.RawMessage(`{"version":1,"compactionId":"c","estimated":true,"beforeTokens":40,"afterTokens":2}`)}}
	a := first.NewSnapshot(entries)
	b := first.Clone().NewSnapshot(entries)
	a.Compaction("c").BeforeTokens = 1
	if b.Compaction("c").BeforeTokens != 40 || first.NewSnapshot(nil).Compaction("c") != nil {
		t.Fatal("a snapshot retained another owner's annotations")
	}
}
