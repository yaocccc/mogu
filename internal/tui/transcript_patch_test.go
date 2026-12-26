package tui

import (
	"reflect"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func TestTranscriptPatchInvalidation(t *testing.T) {
	for _, source := range []string{"fold", "thinking", "language", "stats", "binding", "history", "echo", "deferred", "width"} {
		for _, order := range []string{"patch-first", "patch-last"} {
			t.Run(source+"/"+order, func(t *testing.T) {
				m, d := wideFixture(t)
				tb := focusLive(t, m, d, "a")
				tb.snapshot.Items = []view.Item{
					{ID: "q", Role: "user", Text: "see src/old.go", MessageIndex: 1},
					{ID: "tool", Role: "tool", ToolName: "bash", Text: "output"},
					{ID: "a", Role: "assistant", Thinking: "reason", Text: "first", MessageIndex: 2},
					{ID: "u", Role: "user", Text: "continue", MessageIndex: 3},
					{ID: "b", Role: "assistant", Text: "see src/live.go", MessageIndex: 4},
				}
				tb.assistantStats = map[string]string{"a": "3s"}
				if source == "deferred" {
					tb.snapshot.Items[0] = view.Item{ID: "q", Role: "user", DeferredBytes: 1024}
				}
				if source == "echo" {
					tb.echoes = []*echo{{op: "submit", text: "pending"}}
				}
				tb.dirty = true
				screen(m)
				patch := func() {
					event(m, proto.EventSessionPatch, proto.Patch{Session: tb.session, Revision: tb.snapshot.Revision + 1,
						Deltas: []proto.ItemDelta{{Index: 4, ID: "b", Text: " more"}}})
				}
				if order == "patch-first" {
					patch()
				}
				switch source {
				case "fold":
					for _, b := range tb.doc.Blocks {
						if b.ID == "tool-group:tool" {
							m.transcriptTap(m.lay.mainX+4, m.lay.bodyTop+b.Start-tb.offset, false)
						}
					}
					require.That(t, len(tb.folds) == 1)
				case "thinking":
					before := tb.thinking
					m.key(key('h', tea.ModAlt))
					require.That(t, tb.thinking != before)
				case "language":
					m.setLanguage(i18n.English)
				case "stats":
					tb.assistantStats["a"], tb.dirty = "9s", true
				case "binding":
					meta := tb.snapshot.Meta
					meta.BindingEpoch++
					event(m, proto.EventSessionPatch, proto.Patch{Session: tb.session, Revision: tb.snapshot.Revision + 1, Meta: &meta})
					require.That(t, tb.assistantStats == nil)
				case "history":
					tb.snapshot.Items[0] = view.Item{ID: "q", Role: "user", Text: "src/new.go", Source: "archive"}
					tb.dirty = true
				case "width":
					m.update(tea.WindowSizeMsg{Width: 80, Height: 36})
				case "deferred":
					require.That(t, tb.hasHistoryMarkers)
					m.sel = mouseSelection{area: selTranscript, tab: tb.id, dragging: true, doc: tb.doc.DocumentRows}
				case "echo":
					tb.snapshot.Items[3].OperationID = "submit"
					tb.echoes[0].accepted = true
					tb.settleEcho()
					require.That(t, len(tb.echoes) == 0)
				}
				if order == "patch-last" {
					patch()
				}
				if source == "deferred" {
					screen(m)
					require.That(t, tb.dirty, "frozen marker layout must remain dirty")
					patch()
					m.sel = mouseSelection{}
				}
				check := func() {
					t.Helper()
					screen(m)
					cold := &tab{snapshot: tb.snapshot, ready: true, dirty: true, session: tb.session,
						folds: tb.folds, thinking: tb.thinking, expanded: tb.expanded, assistantStats: tb.assistantStats}
					m.transcript(cold, tb.docWidth, m.lay.bodyHeight)
					got, want := tb.doc, cold.doc
					require.That(t, got.FullText() == want.FullText(), "text differs from cold layout")
					// Compare all navigation metadata, including unexported message targets.
					got.DocumentRows, want.DocumentRows = render.DocumentRows{}, render.DocumentRows{}
					require.That(t, reflect.DeepEqual(got, want), "metadata differs from cold layout")
				}
				check()
				patch()
				if source == "deferred" {
					m.update(tea.WindowSizeMsg{Width: 80, Height: 36})
				}
				check()
			})
		}
	}
}
