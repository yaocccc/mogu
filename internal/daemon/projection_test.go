package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func projectionHandle(t testing.TB, s *Server) *handle {
	t.Helper()
	d := &executionFake{
		Fake:   drivertest.New(drivertest.Config{Kind: "pi", Namespace: "test"}),
		policy: driver.ExecutionPolicy{UnkeyedTurns: true},
	}
	reg, err := driver.NewRegistry(driver.Instance{ID: "worker", Kind: "pi", Driver: d, Health: driver.Ready})
	require.NoError(t, err)
	s.backends = reg
	h := newHandle(s, "", "/fixture")
	w, err := h.routes.controller.Open(t.Context(), reg, "worker", driver.OpenRequest{Epoch: 1, CWD: h.state.Cwd})
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })
	h.routes.writer, h.routes.epoch = w, w.Source().Epoch
	h.phase, h.source, h.availability = proto.PhaseLive, "worker", "available"
	h.nativeRef = catalog.NativeRef{Key: w.Source().Key, Instance: h.source, Availability: h.availability}
	h.state.ID = w.Source().Key.ID
	return h
}

func BenchmarkPublishTailDelta(b *testing.B) {
	for _, n := range []int{100, 10000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			h := projectionHandle(b, &Server{})
			history := make([]session.Item, n)
			for i := range history {
				history[i] = session.Item{ID: fmt.Sprint(i), Role: "user", Text: fmt.Sprintf("history %d", i), MessageIndex: i + 1}
			}
			h.installRouteHistory(session.ProjectedSpan{Items: history, MessageCount: n})
			h.routes.unkeyedStarted = true
			tailAccept(h)
			w := h.routes.writer
			var text strings.Builder
			appendDelta := func() {
				text.WriteByte('x')
				item := session.Item{ID: "answer", Role: "assistant", Running: true, MessageIndex: 1, Text: text.String()}
				h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.MessageUpdated, TurnID: "run",
					Live: &driver.LiveFrame{Items: []session.Item{item}, MessageCount: 1}})
			}
			appendDelta()
			b.ReportAllocs()
			for b.Loop() {
				appendDelta()
			}
			require.That(b, len(h.snapshot.Items[n].Text) == b.N+1, "lost output")
		})
	}
}

func TestDiffItemsChecksPrefixIdentity(t *testing.T) {
	old := []session.Item{{ID: "a", Text: "old"}, {ID: "b", Text: "b"}}
	next := []session.Item{{ID: "a", Text: "new"}, {ID: "b", Text: "b+"}}
	var p proto.Patch
	diffItems(&p, old, next, next[:1])
	require.That(t, p.Items != nil && p.Items.Start == 0, "skipped unpublished changes")
	old[0] = next[0]
	p = proto.Patch{}
	diffItems(&p, old, next, old[:1])
	require.That(t, p.Items == nil && len(p.Deltas) == 1 && p.Deltas[0].Index == 1 && p.Deltas[0].Text == "+")
}

func TestMixedDeltaTailAndTruncation(t *testing.T) {
	s := &Server{}
	h := newHandle(s, "", "/fixture")
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 8)}
	receiver := h.subscribeTestPeer(p, proto.SessionRef{})
	for step, items := range [][]session.Item{
		{{ID: "a", Text: "A"}, {ID: "b", Text: "B"}, {ID: "c", Text: "C"}},
		{{ID: "a", Text: "AA"}, {ID: "b", Text: "B", Running: true}, {ID: "d", Thinking: "new"}},
		{{ID: "a", Text: "AA", Thinking: "think"}},
		{},
	} {
		h.state.Items = items
		h.publish()
		patch := receiveWindowPatch(t, p)
		require.Thatf(t, !(step == 1 && (patch.Items == nil || patch.Items.Start != 1 || len(patch.Deltas) != 1 || patch.Deltas[0].Text != "A")), "mixed text/tail not incremental: %+v", patch)
		require.NoError(t, receiver.Apply(patch))
		want, _ := json.Marshal(h.snapshot)
		got, _ := json.Marshal(receiver)
		require.Thatf(t, string(got) == string(want), "step %d reconstruction mismatch", step)
	}
}
func TestBackpressureDisconnectsOnlySlowReader(t *testing.T) {
	newPeer := func(n int) *peer {
		ctx, cancel := context.WithCancel(t.Context())
		return &peer{ctx: ctx, cancel: cancel, out: make(chan outgoing, n)}
	}
	slow, live := newPeer(1), newPeer(2)
	s := Server{peers: map[*peer]bool{slow: true, live: true}}
	for _, name := range []string{"first", "second"} {
		s.broadcastLocked(event(name, struct{}{}))
	}
	require.That(t, slow.ctx.Err() != nil && live.ctx.Err() == nil && len(live.out) == 2, "backpressure was dropped or applied globally")
}

func TestPiTailAppendKeepsCapturedSnapshotsAndPatchHistory(t *testing.T) {
	h := projectionHandle(t, &Server{})
	// The hidden second message still contributes to the native ordinal.
	h.installRouteHistory(session.ProjectedSpan{MessageCount: 2, Items: []session.Item{
		{ID: "question", Role: "user", Text: "question", MessageIndex: 1},
	}})
	h.routes.unkeyedStarted = true
	tailAccept(h)
	w := h.routes.writer
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 2)}
	client := h.subscribeTestPeer(p, proto.SessionRef{})
	update := func(thinking, text string) proto.Patch {
		t.Helper()
		items := []session.Item{{ID: "thought", Role: "assistant", Thinking: thinking, MessageIndex: 1, Running: true}}
		if text != "" {
			items = append(items, session.Item{ID: "answer", Role: "assistant", Text: text, MessageIndex: 1, Running: true})
		}
		h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.MessageUpdated, TurnID: "run",
			Live: &driver.LiveFrame{MessageCount: 1, Items: items}})
		require.That(t, len(p.out) == 1, "expected one patch for a changed transcript")
		patch := receiveWindowPatch(t, p)
		require.NoError(t, client.Apply(patch))
		want, _ := json.Marshal(h.snapshot)
		got, _ := json.Marshal(client)
		require.That(t, bytes.Equal(got, want), "patch no longer reconstructs the published snapshot")
		return patch
	}
	update("想", "")
	base := &h.snapshot.Items[0]
	patch := update("想想想", "")
	require.That(t, patch.Items == nil && len(patch.Deltas) == 1 && patch.Deltas[0].Index == 1 && patch.Deltas[0].Thinking == "想想", patch)
	require.That(t, client.Items[1].MessageIndex == 3 && client.Meta.MessageCount == 3)
	require.That(t, &h.snapshot.Items[0] == base, "copied private history for a tail append")
	held := h.captureSnapshot()
	page := h.historyPage(len(held.Items), defaultHistoryBytes, h.subs[p])
	h.publish() // An unchanged publication must not release the captured slice.
	update("想想想想", "")
	update("想想想想", "答")
	patch = update("想想想想", "答答答")
	require.That(t, patch.Items == nil && len(patch.Deltas) == 1 && patch.Deltas[0].Index == 2 && patch.Deltas[0].Text == "答答", patch)
	saved := h.captureSnapshot()
	before, _ := json.Marshal(saved)
	read := make(chan bool, 1)
	go func() {
		for range 50 {
			got, err := json.Marshal(saved)
			if err != nil || !bytes.Equal(got, before) {
				read <- false
				return
			}
		}
		read <- true
	}()
	for i := range 20 {
		update("想想想想", strings.Repeat("答", i+4))
	}
	require.That(t, <-read && saved.Items[2].Text == "答答答", "retained text snapshot changed")
	require.That(t, held.Items[1].Thinking == "想想想" && page.Items[1].Thinking == "想想想", "retained thinking changed")
	require.That(t, client.Items[1].Thinking == "想想想想" && client.Items[2].Text == strings.Repeat("答", 23))
	require.That(t, h.itemSize(1) == len(marshal(client.Items[1])), "incorrect cached item size")
	// The driver's cumulative frame includes the correction and its first delta.
	update("new", "corrected答")
	require.That(t, client.Items[1].Thinking == "new" && client.Items[2].Text == "corrected答")
	update("new", "corrected答答")
	require.That(t, client.Items[2].Text == "corrected答答" && saved.Items[2].Text == "答答答")
}
