package tui

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// Compaction summaries start folded and unfold on click, like the Web client.
func TestCompactionSummaryClickExpands(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.snapshot.Items = []view.Item{{ID: "c", Role: "system",
		Text:       "Context compacted — earlier messages retained\n# Summary\nfirst line\n\n- hidden detail",
		Compaction: &view.CompactionMetrics{BeforeTokens: 80000, AfterTokens: 24000}}}
	tb.dirty = true
	screen(m)
	mustNotContain(t, m, "hidden detail")
	click := func() {
		for _, b := range tb.doc.Blocks {
			if b.ID == "c" {
				require.That(t, b.Foldable, "compaction summary is not foldable")
				m.transcriptTap(m.lay.mainX+4, m.lay.bodyTop+b.Start-tb.offset, false)
				screen(m)
				return
			}
		}
		t.Fatal("compaction block missing")
	}
	click()
	mustContain(t, m, "hidden detail")
	mustContain(t, m, "24K tokens")
	click()
	mustNotContain(t, m, "hidden detail")
}
