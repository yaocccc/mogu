package tui

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func readingBlock(t *testing.T, tb *tab, id string) render.Block {
	t.Helper()
	for _, b := range tb.doc.Blocks {
		if b.ID == id {
			return b
		}
	}
	t.Fatalf("missing %q", id)
	return render.Block{}
}

func TestTranscriptFixture(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("../../tests/fixtures/transcript.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name     string
		Thinking bool
		Items    []view.Item
		Groups   [][]string
		Prepend  *struct {
			Count             int
			From, To          string
			Expanded, Earlier bool
		}
	}
	if err := json.Unmarshal(data, &cases); err != nil || len(cases) == 0 {
		t.Fatal("fixture:", err)
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			tb := newTab()
			tb.session, tb.ready, tb.thinking = "fixture", true, tc.Thinking
			m := &Model{daemonScope: daemonScope{cur: tb}}
			tb.snapshot = proto.Snapshot{Revision: 7, Items: tc.Items}
			if p := tc.Prepend; p != nil {
				tb.snapshot.Items, tb.snapshot.ItemBase = tc.Items[p.Count:], p.Count
				tb.folds["tool-group:"+p.From], tb.folds["tool-earlier:"+p.From] = p.Expanded, p.Earlier
				m.transcript(tb, 80, 3)
				tb.follow, tb.offset = false, readingBlock(t, tb, "tool-group:"+p.From).Start
				tb.deferred = &deferredIntent{historyTarget: historyTarget{index: -p.Count}, revision: 7, pending: true}
				page := proto.SessionHistoryPage{Revision: 7, Items: tc.Items[:p.Count]}
				m.historyReply(request{method: proto.MethodSessionHistory, session: tb.session}, tb, raw(page))
				m.transcript(tb, 80, 3)
				header := readingBlock(t, tb, "tool-group:"+p.To)
				group, ok := tb.folds[header.ID]
				earlier, found := tb.folds["tool-earlier:"+p.To]
				if !ok || !found || group != p.Expanded || earlier != p.Earlier || header.Expanded != group || header.Start != tb.offset || tb.follow {
					t.Fatalf("prepend: folds=%v header=%+v offset=%d", tb.folds, header, tb.offset)
				}
			}
			// Open both levels to inspect the actual rendered calls, including earlier ones.
			tb.expanded, tb.dirty, tb.folds = true, true, map[string]bool{}
			m.transcript(tb, 80, 3)
			var groups [][]string
			for _, b := range tb.doc.Blocks {
				if b.Role == "toolGroup" {
					if len(groups) >= len(tc.Groups) || b.ID != "tool-group:"+tc.Groups[len(groups)][0] {
						t.Fatalf("unexpected group header %q", b.ID)
					}
					groups = append(groups, nil)
				} else if render.IsTool(b.Role) {
					i := len(groups) - 1
					groups[i] = append(groups[i], b.ID)
				}
			}
			if !reflect.DeepEqual(groups, tc.Groups) {
				t.Fatalf("groups %v, want %v", groups, tc.Groups)
			}
			for _, it := range tc.Items {
				if it.Error {
					readingBlock(t, tb, it.ID)
				}
			}
		})
	}
}

func TestViewportReflowAndBackground(t *testing.T) {
	t.Parallel()
	tb := newTab()
	tb.session, tb.ready, tb.thinking = "reading", true, true
	tb.snapshot.Items = []view.Item{
		{ID: "one", Role: "assistant", Thinking: strings.Repeat("thought ", 70), Text: "read here"},
		{ID: "end", Role: "user", Text: strings.Repeat("later\n", 30)},
	}
	m := &Model{daemonScope: daemonScope{cur: tb}}
	m.transcript(tb, 90, 6)
	tb.follow, tb.offset = false, readingBlock(t, tb, "one").End-1
	check := func(width int) {
		t.Helper()
		m.transcript(tb, width, 6)
		if want := readingBlock(t, tb, "one").End - 1; tb.follow || tb.offset != want {
			t.Fatalf("lost inline prose: offset %d, want %d", tb.offset, want)
		}
	}
	check(45)
	other := newTab()
	other.id, other.session, other.ready = 2, "other", true
	m.tabs = []*tab{tb, other}
	m.newDraft()
	if m.cur == tb || m.cur == other || !m.cur.follow {
		t.Fatal("draft inherited the reading session's viewport")
	}
	m.transcript(m.cur, 80, 6)
	m.activate(other)
	tb.snapshot.Items[0].Thinking += strings.Repeat("more ", 80)
	tb.dirty = true
	m.transcript(other, 80, 6)
	m.activate(tb)
	check(45)
	if !other.follow {
		t.Fatal("other tab stopped following")
	}
}

func TestViewportRemovalAndNavigation(t *testing.T) {
	t.Parallel()
	tb := newTab()
	tb.session, tb.ready = "reading", true
	tb.snapshot.Items = []view.Item{
		{ID: "first", Role: "user", Text: "first"},
		{ID: "remove", Role: "assistant", Text: "removed"},
		{ID: "stay", Role: "user", Text: strings.Repeat("line\n", 12)},
	}
	m := &Model{daemonScope: daemonScope{cur: tb}}
	m.lay.bodyHeight = 4
	m.transcript(tb, 80, 4)
	if tb.offset != tb.transcriptLines()-4 {
		t.Fatal("did not follow initially")
	}
	m.scroll(readingBlock(t, tb, "remove").Start - tb.offset)
	tb.snapshot.Items[1].Text = ""
	tb.snapshot.Items[0].Text = strings.Repeat("changed ", 70)
	tb.dirty = true
	m.transcript(tb, 80, 4)
	want := readingBlock(t, tb, "stay").Start
	if tb.follow || tb.offset != want {
		t.Fatalf("after removal: offset %d want %d", tb.offset, want)
	}
	m.transcript(tb, 80, 40)
	if tb.follow || tb.offset != want {
		t.Fatal("height-only reflow moved reading anchor")
	}
	m.scroll(100)
	tb.snapshot.Items[2].Text += "new\n"
	tb.dirty = true
	m.transcript(tb, 80, 4)
	if !tb.follow || tb.offset != tb.transcriptLines()-4 {
		t.Fatal("scrolling back to bottom did not resume following")
	}
}

func TestViewportJoinedGroups(t *testing.T) {
	t.Parallel()
	tb := newTab()
	tb.session, tb.ready, tb.thinking = "reading", true, true
	tb.snapshot.Items = []view.Item{{ID: "a", Role: "tool"}, {ID: "think", Role: "thinking", Text: "plan"}, {ID: "b", Role: "tool"}, {ID: "tail", Role: "user", Text: strings.Repeat("later\n", 30)}}
	tb.folds["tool-group:b"], tb.folds["tool-earlier:b"] = true, false
	m := &Model{daemonScope: daemonScope{cur: tb}}
	m.transcript(tb, 80, 4)
	tb.follow, tb.offset = false, readingBlock(t, tb, "tool-group:b").Start
	tb.thinking, tb.dirty = false, true
	m.transcript(tb, 80, 4)
	header := readingBlock(t, tb, "tool-group:a")
	if earlier, ok := tb.folds["tool-earlier:a"]; !ok || earlier || !header.Expanded || header.Start != tb.offset {
		t.Fatalf("lost joined group: %+v, offset %d, folds %v", header, tb.offset, tb.folds)
	}
	tb.offset = readingBlock(t, tb, "b").Start
	tb.folds[header.ID], tb.dirty = false, true
	m.transcript(tb, 80, 4)
	if tb.offset != header.Start {
		t.Fatalf("folded child at %d, want header %d", tb.offset, header.Start)
	}
}

func TestViewportResolvedMarker(t *testing.T) {
	t.Parallel()
	for _, summary := range []bool{false, true} {
		tb := newTab()
		tb.session, tb.ready = "reading", true
		tb.snapshot.Items = []view.Item{
			{ID: "old", Role: "user", Text: strings.Repeat("before ", 60)},
			{Role: "tool", DeferredBytes: 100},
			{ID: "tail", Role: "user", Text: strings.Repeat("after\n", 20)},
		}
		id := markerID(1)
		if summary {
			tb.snapshot.Items[1] = view.Item{Role: "tool", ToolSummary: true}
			id = "tool-group:" + id
			tb.folds[id] = false
			tb.folds["tool-earlier:"+markerID(1)] = true
		}
		m := &Model{daemonScope: daemonScope{cur: tb}}
		m.transcript(tb, 80, 5)
		tb.follow, tb.offset = false, readingBlock(t, tb, id).Start
		// A replacement patch can resolve a placeholder without a chunk reply.
		tb.snapshot.Items[1] = view.Item{ID: "full", Role: "tool"}
		tb.dirty = true
		m.transcript(tb, 45, 5)
		header := readingBlock(t, tb, "tool-group:full")
		if header.Start != tb.offset || tb.follow {
			t.Fatalf("summary=%t, resolved row %d, offset %d", summary, header.Start, tb.offset)
		}
		if summary {
			if open, ok := tb.folds[header.ID]; !ok || open || !tb.folds["tool-earlier:full"] {
				t.Fatalf("lost explicit marker choices %v", tb.folds)
			}
		}
	}
}
