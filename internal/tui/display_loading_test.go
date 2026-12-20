package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestDisplayLoadingViewports(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 40)
	item := resolvedItem()
	row := &item.Display.Blocks[0].Rows[0]
	row.Marker = []view.PluginSpan{{Text: "[loading]"}}
	d.on(proto.MethodSessionToolView, func(proto.Frame) (any, *proto.Error) {
		return toolReply("ROW", "Brief", &view.DisplayOpen{Kind: "subsession", Intro: []view.DisplayBlock{{Kind: "text", Text: "⠋ intro [loading]"}}}), nil
	})
	tb.snapshot.Items, tb.snapshot.Meta.Busy, tb.dirty = []view.Item{item}, true, true
	m.frame = 1
	mustContain(t, m, " ROW")
	cached := tb.doc.DocumentRows
	m.frame++
	mustContain(t, m, " ROW")
	require.That(t, cached == tb.doc.DocumentRows, "frame rebuilt the transcript")

	// A busy child with trailing prose has no activity header to drive ticks.
	tb.snapshot.Meta.Busy, tb.dirty = false, true
	items := []view.Item{item, {Role: "assistant", ID: "tail", Text: "after"}}
	script.then(reply(proto.WorkerTranscript{Revision: 1, Items: items, Busy: true, Omitted: 2}))
	clickTaskRow(t, m, d)
	w := m.inspector.child
	w.toggleTools()
	mustContain(t, m, "⠋ intro [loading]")
	require.That(t, strings.Count(screen(m), " ROW") == 2, "parent and child must use the same marker")
	now := time.Now().Add(time.Minute)
	ok, every := m.needsTick(now)
	require.That(t, len(w.doc.ActivityRows) == 0 && (!ok || every != frameEvery), "static marker triggered animation ticks")
	cached = w.doc.DocumentRows
	m.frame++
	require.That(t, strings.Count(screen(m), " ROW") == 2)
	require.That(t, cached == w.doc.DocumentRows, "frame rebuilt the child transcript")
	script.then(reply(proto.WorkerTranscript{Revision: 2, Unchanged: true, Ended: true}))
	pollPage(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	require.That(t, strings.Count(screen(m), " ROW") == 2, "ending the run must preserve declared markers")
	ok, _ = m.needsTick(now)
	require.That(t, !ok, "idle markers kept the clock running")
}
