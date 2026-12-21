package daemon

import (
	"encoding/json"
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
	"weak"

	"github.com/yaocccc/mogu/internal/daemon/extensions/subsession"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestToolProjectionRequiresNativeOwner(t *testing.T) {
	h, _ := childFixture(t)
	h.display.registry = displayRegistry(t)
	item := view.Item{Role: "tool", ToolName: "inspect"}
	require.That(t, h.toolDisplay(item) != nil, "writer before native member publication")
	h.routes.writer = nil
	require.That(t, h.toolDisplay(item) == nil, "ownerless item inherited a native card")
	require.That(t, !h.childViews().HasChildren(h.itemDriver(), "audit"), "ownerless item inherited a reader")
}

func TestSubsessionTaskRechecksCachedParent(t *testing.T) {
	const other = "00000000-0000-4000-8000-000000000002"
	h, q := childFixture(t)
	item := &h.state.Items[0]
	details := item.Details
	replacement := json.RawMessage(strings.Replace(string(details), childID, other, 1))
	h.observeToolReports(item.ToolName, item.ToolID, details)
	first, err := h.subsessionTask(q)
	require.That(t, err == nil && first.Transcript.ID == childID)
	h.transcripts = map[string]*transcriptEntry{childID: {parent: first.parent}}
	for _, query := range []proto.WorkerTranscriptParams{q, {ID: childID}} {
		cached, err := h.subsessionTask(query)
		require.That(t, err == nil && cached.Transcript == first.Transcript, "reparsed unchanged report")
		h.coldMember.Key.Kind = "codex"
		_, err = h.subsessionTask(query)
		require.That(t, err != nil && err.Code == proto.CodeNotFound)
		h.coldMember.Key.Kind = ""
		h.observeToolReports(item.ToolName, item.ToolID, replacement)
		_, err = h.subsessionTask(query)
		require.That(t, err != nil && err.Code == proto.CodeNotFound)
		h.observeToolReports(item.ToolName, item.ToolID, details)
	}
	item.Details = details[:len(details)-1]
	_, err = h.subsessionTask(q)
	require.That(t, err != nil && err.Code == proto.CodeNotFound)
	item.Details = replacement
	h.observeToolReports(item.ToolName, item.ToolID, replacement)
	replaced, err := h.subsessionTask(q)
	require.That(t, err == nil && replaced.Transcript.ID == other)
}

func TestSubsessionMessageLayouts(t *testing.T) {
	tpl, err := toolview.CompileTranscript("reviews", []byte(`{"driver":["pi"],"tool":"audit",
		"each":"details.jobs","index":".slot","ref":".ref","rpc":"audit.transcript","messages":{
			"user":{"source":"json_line","when":{"path":".request","exists":true},
				"blocks":[{"kind":"heading","text":{"path":".request"}}]},
			"assistant":{"source":"json","when":{"path":".ok","eq":true},
				"blocks":[{"kind":"code","value":{"path":".files","format":"lines"}}]}}}`))
	require.NoError(t, err)
	plainView, err := toolview.CompileTranscript("reviews", []byte(`{"driver":["pi"],"tool":"other",
		"each":"details.jobs","index":".slot","ref":".ref","rpc":"audit.transcript"}`))
	require.NoError(t, err)
	registry := toolview.New(tpl, plainView)
	defer runtime.KeepAlive(registry)
	reader := childReader{kind: "pi", name: "ext.audit", registry: weak.Make(registry)}
	const prompt = "Format:\n{\"example\":1}\nprefix {\"request\":\"wrong\"}\n {\"request\":\"first\"} \r\n{\"request\":\"last\"}"
	const answer = "{\n\"ok\":true,\"files\":[\"a\",\"b\"]\n}"
	replay := childReplay(t)
	replay.Apply(subsession.ReplayRead{Batch: subsession.Batch{Reset: true, Records: []json.RawMessage{
		[]byte(`{"type":"worker_transcript_header","entries":[]}`),
		[]byte(fmt.Sprintf(`{"type":"message_end","message":{"role":"user","content":%q}}`, prompt)),
		[]byte(fmt.Sprintf(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":%q}]}}`, answer)),
	}}})
	require.NoError(t, replay.Err)
	items, tail := replay.ItemParts()
	got, omitted := reader.boundItems(items, tail, subsessionTranscriptBytes)
	require.That(t, omitted == 0 && len(got) == 2 && got[0].Text == prompt && got[1].Text == answer, got)
	require.That(t, got[0].Display != nil && got[1].Display != nil, "missing replay displays")
	require.That(t, got[0].Display.Plugin == "reviews" && got[0].Display.Detail[0].Spans[0].Text == "first" && got[1].Display.Detail[0].Text == "• a\n• b", got)
	require.That(t, items[0].Display == nil && items[1].Display == nil, "mutated replay")
	limited, _ := reader.boundItems(items, tail, itemSize(&items[0])+itemSize(&items[1]))
	require.That(t, reflect.DeepEqual(limited, items), "display exceeded reply budget")
	reader.name = "other"
	plain, _ := reader.boundItems(items, tail, subsessionTranscriptBytes)
	require.That(t, reflect.DeepEqual(plain, items), "layout crossed tool binding")
}

func TestSubsessionTranscriptTailRevision(t *testing.T) {
	var h handle
	e := transcriptEntry{replay: childReplay(t)}
	apply := func(reset bool, records ...json.RawMessage) proto.WorkerTranscript {
		t.Helper()
		batch := subsession.Batch{Records: records, Reset: reset}
		r := e.replay
		r.Apply(subsession.ReplayRead{Batch: batch})
		require.NoError(t, r.Err)
		items, tail := r.ItemParts()
		var out proto.WorkerTranscript
		out.Items, out.Omitted = childReader{}.boundItems(items, tail, subsessionTranscriptBytes)
		h.transcriptRead(&e, nil, subsession.Cursor{}, batch, nil, r, out)
		return e.out
	}
	header := json.RawMessage(`{"type":"worker_transcript_header","entries":[]}`)
	user := func(s string) json.RawMessage {
		return json.RawMessage(`{"type":"message_end","message":{"role":"user","content":"` + s + `"}}`)
	}
	delta := func(s string) json.RawMessage {
		return json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"` + s + `"}}`)
	}
	initial := apply(true, header, user("old"), delta("a"))
	changed := apply(false, delta("b"))
	require.That(t, changed.Revision != initial.Revision && initial.Items[1].Text == "a" && changed.Items[1].Text == "ab")
	items, tail := e.replay.ItemParts()
	require.That(t, tail != nil && items[1].Text == "a")
	full := e.replay.View().Items
	exact := itemSize(&full[0]) + itemSize(&full[1])
	for _, limit := range []int{exact, exact - 1, 2} {
		got, omitted := childReader{}.boundItems(items, tail, limit)
		want, skipped := childReader{}.boundItems(full, nil, limit)
		require.Thatf(t, omitted == skipped && reflect.DeepEqual(got, want), "tail changed bounded output at limit %d", limit)
	}
	require.That(t, apply(false, delta("")).Revision == changed.Revision, "no-op advanced revision")
	replaced := apply(true, header, user("new"), delta("ab"))
	require.That(t, replaced.Revision != changed.Revision && replaced.Items[0].Text == "new")
}

func BenchmarkSubsessionTranscriptTail(b *testing.B) {
	for _, n := range []int{64, 2048} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			records := []json.RawMessage{[]byte(`{"type":"worker_transcript_header","entries":[]}`)}
			body := strings.Repeat("x", 8192)
			for i := range n {
				records = append(records, []byte(fmt.Sprintf(`{"type":"message_end","message":{"role":"user","content":"%d%s"}}`, i, body)))
			}
			delta := json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"a"}}`)
			r := childReplay(b)
			r.Apply(subsession.ReplayRead{Batch: subsession.Batch{Records: append(records, delta)}})
			r.Apply(subsession.ReplayRead{Batch: subsession.Batch{Records: []json.RawMessage{delta}}})
			require.Thatf(b, r.TailOnly() && len(r.View().Items) == n+1, "invalid replay: %v", r.Err)
			b.ReportAllocs()
			for b.Loop() {
				items, tail := r.ItemParts()
				childReader{}.boundItems(items, tail, subsessionTranscriptBytes)
			}
		})
	}
}

// Replies stay below the bound by dropping the oldest items; a single huge
// item keeps its tail.
func TestBoundTranscriptItems(t *testing.T) {
	var items []view.Item
	for i := range 20 {
		items = append(items, view.Item{ID: string(rune('a' + i)), Text: strings.Repeat("x", 1<<20)})
	}
	kept, omitted := childReader{}.boundItems(items, nil, subsessionTranscriptBytes)
	b, _ := json.Marshal(kept)
	require.Thatf(t, omitted != 0 && omitted+len(kept) == 20 && kept[len(kept)-1].ID == "t" &&
		len(b) <= subsessionTranscriptBytes, "kept %d omitted %d size %d", len(kept), omitted, len(b))
	huge := []view.Item{{ID: "h", Text: strings.Repeat("中", 4<<20), Details: json.RawMessage(`"` + strings.Repeat("d", 4<<20) + `"`)}}
	kept, omitted = childReader{}.boundItems(huge, nil, subsessionTranscriptBytes)
	b, _ = json.Marshal(kept)
	require.Thatf(t, omitted == 0 && len(kept) == 1 && len(b) <= subsessionTranscriptBytes && utf8.ValidString(kept[0].Text) &&
		kept[0].Details == nil, "huge: omitted %d size %d", omitted, len(b))
	kept, omitted = childReader{}.boundItems(nil, nil, 10)
	require.That(t, kept == nil && omitted == 0, kept, omitted)
}
