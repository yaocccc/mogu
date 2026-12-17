package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestHistoryPagesStayWithinItemBudget(t *testing.T) {
	for _, budget := range []int{minHistoryBytes, defaultHistoryBytes, maxHistoryBytes} {
		limit := maxHistoryItems
		if budget > defaultHistoryBytes {
			limit = maxOlderItems
		}
		h := handle{snapshot: proto.Snapshot{Revision: 8}}
		for i := range 381 {
			v := view.Item{ID: fmt.Sprint(i), Role: "assistant", Text: strings.Repeat("<", i%250)}
			if i == 100 {
				v.ID = strings.Repeat("i", maxHistoryBytes+17)
			}
			h.snapshot.Items = append(h.snapshot.Items, v)
		}
		for before := len(h.snapshot.Items); before > 0; {
			p := h.historyPage(before, budget, false)
			if p.Revision != 8 || p.ItemBase < 0 || p.ItemBase >= before || p.ItemBase+len(p.Items) != before || len(p.Items) > limit || len(marshal(p.Items)) > budget {
				t.Fatalf("budget %d, bad page at %d", budget, before)
			}
			for i, v := range p.Items {
				orig := h.snapshot.Items[p.ItemBase+i]
				if v.DeferredBytes == 0 {
					require.That(t, bytes.Equal(marshal(orig), marshal(v)), "item reordered or lost")
				} else if v.DeferredBytes != len(marshal(orig)) || v.Role != orig.Role || len(marshal(orig))+2 <= budget {
					t.Fatal("incorrect marker")
				}
			}
			before = p.ItemBase
		}
	}
	require.That(t, pageBudget(1) == minHistoryBytes && pageBudget(1<<30) == maxHistoryBytes, "unbounded page")
}

func TestOlderHistoryPageSize(t *testing.T) {
	for _, size := range []int{40, 4096} {
		h := handle{snapshot: proto.Snapshot{Revision: 8}}
		for i := range 500 {
			h.snapshot.Items = append(h.snapshot.Items, view.Item{ID: fmt.Sprint(i), Role: "user", Text: strings.Repeat("x", size)})
		}
		snap := h.snapshot
		w := h.subscribeWindow(&snap, defaultHistoryBytes, false)
		older := h.historyPage(snap.ItemBase, maxHistoryBytes, false)
		if w.budget != defaultHistoryBytes || len(snap.Items) > 100 || len(older.Items) <= len(snap.Items) ||
			older.ItemBase+len(older.Items) != snap.ItemBase || len(marshal(older.Items)) > maxHistoryBytes {
			t.Fatalf("size %d: initial %d, older %d, base %d", size, len(snap.Items), len(older.Items), older.ItemBase)
		}
		require.Thatf(t, size != 40 || len(older.Items) == 256, "short items still capped at %d", len(older.Items))
	}
}

func receiveWindowPatch(t *testing.T, p *peer) proto.Patch {
	t.Helper()
	var f proto.Frame
	var patch proto.Patch
	require.NoError(t, json.Unmarshal((<-p.out).data, &f))
	require.NoError(t, json.Unmarshal(f.Data, &patch))
	return patch
}

func TestWindowStreamKeepsCompleteTail(t *testing.T) {
	h := handle{snapshot: proto.Snapshot{Revision: 1, Items: []view.Item{{ID: "old", Text: strings.Repeat("x", defaultHistoryBytes-10)}, {ID: "tail", Role: "assistant", Text: "start"}}}, subs: map[*peer]*transcriptWindow{}}
	subscribe := func() (*peer, proto.Snapshot) {
		p := &peer{ctx: context.Background(), out: make(chan outgoing, 1)}
		snap := h.snapshot
		h.subs[p] = h.subscribeWindow(&snap, defaultHistoryBytes, false)
		return p, snap
	}
	early, complete := subscribe()
	var late *peer
	var deferred proto.Snapshot
	for i := range 4 {
		d := proto.ItemDelta{Index: 1, ID: "tail", Text: strings.Repeat("a", 30<<10)}
		patch := proto.Patch{Revision: h.snapshot.Revision + 1, Deltas: []proto.ItemDelta{d}}
		h.snapshot.Items[1].Text += d.Text
		h.advanceItemSizes(patch, len(h.snapshot.Items), h.snapshot.Items)
		h.snapshot.Revision = patch.Revision
		h.emitPatch(patch)
		got := receiveWindowPatch(t, early)
		if !slices.Equal(got.Deltas, patch.Deltas) || got.Items != nil || !proto.ApplyPatch(&complete, got) {
			t.Fatalf("patch %d lost complete tail", i+1)
		}
		require.That(t, complete.Items[len(complete.Items)-1].Text == h.snapshot.Items[1].Text, "client and source transcripts differ")
		if late != nil {
			marker := receiveWindowPatch(t, late)
			if len(marker.Deltas) != 0 || !proto.ApplyPatch(&deferred, marker) || deferred.Items[len(deferred.Items)-1].DeferredBytes != h.itemSize(1) {
				t.Fatal("expected updated marker for late subscriber")
			}
		}
		if i == 2 {
			late, deferred = subscribe()
			require.That(t, deferred.Items[len(deferred.Items)-1].DeferredBytes != 0, "expected initial marker for late subscriber")
		}
	}
}

func TestWindowPatchFanoutMatchesSinglePeerBytes(t *testing.T) {
	items := []view.Item{
		{ID: "stream", Role: "assistant", Text: strings.Repeat("s", defaultHistoryBytes) + "!"},
		{ID: "tool", Role: "tool", HasResult: true, Text: strings.Repeat("x", 1<<20)},
		{ID: "tail", Role: "assistant", Text: strings.Repeat("t", 800)},
	}
	h := handle{snapshot: proto.Snapshot{Revision: 2, Items: items}}
	h.routes.dialogs = map[string]*routeDialog{"private": {}}
	patch := proto.Patch{Session: "test", Revision: 2,
		Meta:   &proto.SessionMeta{Dialogs: []proto.Dialog{{ID: "private"}}},
		Deltas: []proto.ItemDelta{{Index: 0, ID: "stream", Text: "!"}},
		Items:  &proto.ItemsPatch{Start: 1, Items: items[1:]},
	}
	want := map[*peer][]byte{}
	subs := map[*peer]*transcriptWindow{}
	for _, window := range []transcriptWindow{
		{budget: defaultHistoryBytes},
		{budget: defaultHistoryBytes, lazyToolDetails: true},
		{budget: defaultHistoryBytes, lazyToolDetails: true, fullTailEnd: 1, fullTailID: "stream"},
		{budget: minHistoryBytes, lazyToolDetails: true},
	} {
		for _, native := range []bool{true, false} {
			for range 2 {
				p := &peer{ctx: t.Context(), out: make(chan outgoing, 1)}
				p.logical.Store(native)
				p.routes.Store(native)
				w := window
				w.chunk = []byte("previous revision")
				subs[p] = &w
				single := window
				h.subs = map[*peer]*transcriptWindow{p: &single}
				h.emitPatch(patch)
				want[p] = (<-p.out).data
			}
		}
	}
	h.subs = subs
	h.emitPatch(patch)
	for p, w := range subs {
		if !bytes.Equal((<-p.out).data, want[p]) || w.chunk != nil {
			t.Fatalf("fanout changed wire bytes or retained stale chunk: %+v", w)
		}
		if w.budget == minHistoryBytes {
			require.That(t, w.fullTailEnd == 0 && w.fullTailID == "", "reset retained a tail")
		} else {
			require.That(t, w.fullTailEnd == len(items) && w.fullTailID == "tail", "replacement lost its tail")
		}
	}
}

func TestWindowPatchSizeAndLegacySubscriber(t *testing.T) {
	h := handle{snapshot: proto.Snapshot{Revision: 1, Items: []view.Item{{ID: "a", Role: "assistant"}}}, subs: map[*peer]*transcriptWindow{}}
	w, legacy := &peer{ctx: context.Background(), out: make(chan outgoing, 1)}, &peer{ctx: context.Background(), out: make(chan outgoing, 1)}
	snap := h.snapshot
	h.subs[w] = h.subscribeWindow(&snap, minHistoryBytes, false)
	h.subs[legacy] = nil
	h.itemSize(0)
	for _, d := range []proto.ItemDelta{{Index: 0, ID: "a", Text: "<&", Thinking: "\n"}, {Index: 0, ID: "a", Text: strings.Repeat("<", 196)}, {Index: 0, ID: "a", Text: "!"}} {
		next := slices.Clone(h.snapshot.Items)
		next[0].Text += d.Text
		next[0].Thinking += d.Thinking
		p := proto.Patch{Session: "s", Revision: h.snapshot.Revision + 1, Deltas: []proto.ItemDelta{d}}
		h.advanceItemSizes(p, 1, next)
		h.snapshot.Items = next
		h.snapshot.Revision = p.Revision
		h.emitPatch(p)
		want := len(marshal(next[0]))
		if h.itemSize(0) != want {
			t.Fatalf("size=%d, want %d", h.itemSize(0), want)
		}
		full, window := receiveWindowPatch(t, legacy), receiveWindowPatch(t, w)
		require.That(t, len(full.Deltas) == 1 && full.Deltas[0] == d, "legacy patch changed")
		if want+2 > minHistoryBytes {
			require.That(t, window.Items != nil && window.Items.Items[0].DeferredBytes == want && len(window.Deltas) == 0, "oversized delta or missing marker")
		} else if len(window.Deltas) != 1 {
			t.Fatal("expected ordinary delta")
		}
	}
	// Replacing only the oversized final item refreshes its marker.
	p := proto.Patch{Session: "s", Revision: h.snapshot.Revision + 1, Items: &proto.ItemsPatch{Start: 0, Items: h.snapshot.Items}}
	h.advanceItemSizes(p, 1, h.snapshot.Items)
	h.snapshot.Revision = p.Revision
	h.emitPatch(p)
	if res := receiveWindowPatch(t, w); res.WindowReset || res.Items == nil || res.Items.Items[0].DeferredBytes != h.itemSize(0) {
		t.Fatal(res)
	}
	receiveWindowPatch(t, legacy)
	// The marker and a second item each fit on their own but exceed the
	// budget together, so only the window subscriber must reset.
	next := append(slices.Clone(h.snapshot.Items), view.Item{ID: "b", Role: "user", Text: strings.Repeat("b", minHistoryBytes-60)})
	p = proto.Patch{Session: "s", Revision: h.snapshot.Revision + 1, Items: &proto.ItemsPatch{Start: 0, Items: next}}
	h.advanceItemSizes(p, 1, next)
	h.snapshot.Items, h.snapshot.Revision = next, p.Revision
	h.emitPatch(p)
	if res := receiveWindowPatch(t, w); !res.WindowReset || res.Revision != p.Revision || res.Items != nil {
		t.Fatal(res)
	}
	if res := receiveWindowPatch(t, legacy); res.Items == nil || res.WindowReset {
		t.Fatal("legacy reset")
	}
}

func TestWindowRollingStreamReplacement(t *testing.T) {
	var items []view.Item
	for i := range streamRows {
		items = append(items, view.Item{ID: fmt.Sprint(i), Role: "assistant", Text: fmt.Sprintf("progress %d", i)})
	}
	h := handle{snapshot: proto.Snapshot{Revision: 1, Items: items}}
	snap := h.snapshot
	w := h.subscribeWindow(&snap, defaultHistoryBytes, true)
	// A trim replaces more than an initial page, but still fits the byte budget.
	next := append(slices.Clone(items[streamRows/4:]), view.Item{ID: "latest", Role: "assistant", Text: "latest"})
	p := proto.Patch{Revision: 2, Items: &proto.ItemsPatch{Items: next}}
	h.advanceItemSizes(p, len(items), next)
	h.snapshot.Items, h.snapshot.Revision = next, p.Revision
	require.That(t, !h.prepareWindowPatch(&p, w), "expanded the ordinary patch limit")
	h.routes.stream.rows = make([]driver.Event, len(next))
	require.That(t, h.prepareWindowPatch(&p, w), "rolling the stream required a new subscription")
	require.That(t, proto.ApplyPatch(&snap, p) && bytes.Equal(marshal(snap.Items), marshal(next[snap.ItemBase:])), "stale tail")
}

func TestWindowOversizedRunningToolReplacement(t *testing.T) {
	prefix := []view.Item{{ID: "u", Role: "user", Text: "hi"}, {ID: "a", Role: "assistant", Text: "done"}}
	h := handle{snapshot: proto.Snapshot{Revision: 1, Items: prefix}, subs: map[*peer]*transcriptWindow{}}
	newPeer := func() *peer { return &peer{ctx: context.Background(), out: make(chan outgoing, 1)} }
	lazy, plain, legacy := newPeer(), newPeer(), newPeer()
	lazySnap, plainSnap := h.snapshot, h.snapshot
	h.subs[lazy] = h.subscribeWindow(&lazySnap, defaultHistoryBytes, true)
	h.subs[plain] = h.subscribeWindow(&plainSnap, defaultHistoryBytes, false)
	h.subs[legacy] = nil
	legacySnap := h.snapshot
	step := func(next []view.Item) proto.Patch {
		p := proto.Patch{Session: "s", Revision: h.snapshot.Revision + 1}
		diffItems(&p, h.snapshot.Items, next, nil)
		h.advanceItemSizes(p, len(h.snapshot.Items), next)
		h.snapshot.Items, h.snapshot.Revision = next, p.Revision
		h.emitPatch(p)
		got := receiveWindowPatch(t, legacy)
		require.That(t, !got.WindowReset && proto.ApplyPatch(&legacySnap, got) && bytes.Equal(marshal(legacySnap.Items), marshal(next)), "legacy patch changed")
		return p
	}
	tool := func(extra int, running bool) view.Item {
		return view.Item{ID: "tool", Role: "toolResult", ToolID: "cmd", ToolName: "bash", Running: running, HasResult: !running,
			EstimatedTokens: 17000 + extra, Text: strings.Repeat("x", 70<<10+4*extra)}
	}
	expectMarker := func(c *peer, snap *proto.Snapshot, running bool) {
		t.Helper()
		got := receiveWindowPatch(t, c)
		require.That(t, !got.WindowReset && len(got.Deltas) == 0 && proto.ApplyPatch(snap, got), "expected marker patch")
		n := len(snap.Items)
		require.That(t, snap.ItemBase+n == 3 && bytes.Equal(marshal(snap.Items[:n-1]), marshal(prefix[snap.ItemBase:])), "lost complete prefix")
		last := snap.Items[n-1]
		require.That(t, last.ID == "tool" && last.Running == running && last.DeferredBytes == h.itemSize(2), "stale marker")
	}
	// A new oversized tail after complete items, then replacements whose
	// estimate and text change each time.
	for i := range 3 {
		p := step(append(slices.Clip(prefix), tool(i, true)))
		require.That(t, p.Items != nil && p.Items.Start == 2 && len(p.Deltas) == 0, "expected tail replacement")
		expectMarker(lazy, &lazySnap, true)
		expectMarker(plain, &plainSnap, true)
	}
	// Completion restores the summary for lazy readers.
	step(append(slices.Clip(prefix), tool(3, false)))
	got := receiveWindowPatch(t, lazy)
	require.That(t, !got.WindowReset && proto.ApplyPatch(&lazySnap, got) && lazySnap.Items[len(lazySnap.Items)-1].ToolSummary, "expected summary")
	expectMarker(plain, &plainSnap, false)
	// Neither summaries nor markers can make this entire suffix fit.
	next := append(slices.Clip(prefix[:1]), view.Item{ID: "a", Role: "assistant", Text: strings.Repeat("r", defaultHistoryBytes-100)}, h.snapshot.Items[2], tool(4, true))
	next[3].ID = "tool2"
	step(next)
	for _, c := range []*peer{lazy, plain} {
		got := receiveWindowPatch(t, c)
		require.That(t, got.WindowReset && got.Items == nil && got.Revision == h.snapshot.Revision, "expected reset")
	}
}

func runningWorkerBatch() view.Item {
	tasks := make([]map[string]any, 11)
	for i := range tasks {
		tasks[i] = map[string]any{"index": i, "status": "running", "objective": strings.Repeat("work", 2048)}
	}
	return view.Item{ID: "tool:worker", Role: "tool", ToolName: "worker", ToolID: "worker", Running: true, Details: marshal(map[string]any{"kind": "worker-ui", "tasks": tasks})}
}

func TestWindowWorkerProgressWithFollowingItem(t *testing.T) {
	// The worker is larger than the page, and is no longer the last item.
	worker := runningWorkerBatch()
	h := handle{snapshot: proto.Snapshot{Revision: 1, Items: []view.Item{
		{ID: "answer", Role: "assistant", Text: "before"}, worker, {ID: "other", Role: "tool", Running: true},
	}}, subs: map[*peer]*transcriptWindow{}}
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 1)}
	snap := h.snapshot
	h.subs[p] = h.subscribeWindow(&snap, defaultHistoryBytes, true)
	require.That(t, snap.Items[1].DeferredBytes > defaultHistoryBytes)
	for step := range 11 {
		next := slices.Clone(h.snapshot.Items)
		next[0].Text += "!"
		next[1].Text += "progress"
		if step%2 == 0 {
			next[1].EstimatedTokens++ // Whole replacement rather than a text delta.
		}
		patch := proto.Patch{Revision: h.snapshot.Revision + 1}
		diffItems(&patch, h.snapshot.Items, next, nil)
		h.advanceItemSizes(patch, len(h.snapshot.Items), next)
		h.snapshot.Items, h.snapshot.Revision = next, patch.Revision
		h.emitPatch(patch)
		got := receiveWindowPatch(t, p)
		require.Thatf(t, !got.WindowReset && proto.ApplyPatch(&snap, got), "progress %d required resubscription", step)
		page := h.historyPage(len(next), defaultHistoryBytes, true)
		require.That(t, bytes.Equal(marshal(snap.Items), marshal(page.Items)), "window differs from fresh subscription")
		require.That(t, snap.Items[1].DeferredBytes == len(marshal(next[1])) && len(next[1].Details) > defaultHistoryBytes)
	}
}
