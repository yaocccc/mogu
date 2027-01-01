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
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/daemon/transcript"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

const minHistoryBytes = transcript.MinPageBytes

func TestHistoryPagesStayWithinItemBudget(t *testing.T) {
	for _, budget := range []int{minHistoryBytes, defaultHistoryBytes, maxHistoryBytes} {
		limit := maxHistoryItems
		if budget > defaultHistoryBytes {
			limit = maxOlderItems
		}
		var h handle
		h.snapshot = proto.Snapshot{Revision: 8}
		for i := range 381 {
			v := view.Item{ID: fmt.Sprint(i), Role: "assistant", Text: strings.Repeat("<", i%250)}
			if i == 100 {
				v.ID = strings.Repeat("i", maxHistoryBytes+17)
			}
			h.snapshot.Items = append(h.snapshot.Items, v)
		}
		for before := len(h.snapshot.Items); before > 0; {
			p := h.historyPage(before, budget, &transcriptWindow{budget: budget})
			require.Thatf(t, p.Revision == 8 && p.ItemBase >= 0 && p.ItemBase < before && p.ItemBase+len(p.Items) == before && len(p.Items) <= limit && len(marshal(p.Items)) <= budget,
				"budget %d, bad page at %d", budget, before)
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
	var h handle
	for requested, want := range map[int]int{1: minHistoryBytes, 0: defaultHistoryBytes, 1 << 30: maxHistoryBytes} {
		w := h.subscribeWindow(&proto.Snapshot{}, proto.SessionRef{MaxBytes: requested})
		require.That(t, w.budget == want, "unbounded page", requested)
	}
}

func TestOlderHistoryPageSize(t *testing.T) {
	for _, size := range []int{40, 4096} {
		var h handle
		h.snapshot = proto.Snapshot{Revision: 8}
		for i := range 500 {
			h.snapshot.Items = append(h.snapshot.Items, view.Item{ID: fmt.Sprint(i), Role: "user", Text: strings.Repeat("x", size)})
		}
		snap := h.snapshot
		w := h.subscribeWindow(&snap, proto.SessionRef{MaxBytes: defaultHistoryBytes})
		older := h.historyPage(snap.ItemBase, maxHistoryBytes, w)
		require.Thatf(t, w.budget == defaultHistoryBytes && len(snap.Items) <= 100 && len(older.Items) > len(snap.Items) && older.ItemBase+len(older.Items) == snap.ItemBase && len(marshal(older.Items)) <= maxHistoryBytes, "size %d: initial %d, older %d, base %d", size, len(snap.Items), len(older.Items), older.ItemBase)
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

func (h *handle) attachTestWindow(budget int, lazy bool) (*peer, proto.Snapshot) {
	p := &peer{ctx: context.Background(), out: make(chan outgoing, 1)}
	return p, h.subscribeTestPeer(p, proto.SessionRef{MaxBytes: budget, LazyToolDetails: lazy})
}

func (h *handle) subscribeTestPeer(p *peer, opts proto.SessionRef) proto.Snapshot {
	if h.subs == nil {
		h.subs = make(map[*peer]*transcriptWindow)
	}
	snap := h.snapshot
	snap.Meta = h.subscriptionMeta(p)
	h.subs[p] = h.subscribeWindow(&snap, opts)
	return snap
}

func (h *handle) publishTestWindow(p proto.Patch, next []view.Item) {
	h.snapshot.Items, h.snapshot.Revision = next, p.Revision
	h.emitProjectedPatch(p, false)
}

func TestWindowStreamKeepsCompleteTail(t *testing.T) {
	h := handle{subs: map[*peer]*transcriptWindow{}}
	h.snapshot = proto.Snapshot{Revision: 1, Items: []view.Item{{ID: "old", Text: strings.Repeat("x", defaultHistoryBytes-10)}, {ID: "tail", Role: "assistant", Text: "start"}}}
	early, complete := h.attachTestWindow(defaultHistoryBytes, false)
	var late *peer
	var deferred proto.Snapshot
	for i := range 4 {
		d := proto.ItemDelta{Index: 1, ID: "tail", Text: strings.Repeat("a", 30<<10)}
		patch := proto.Patch{Revision: h.snapshot.Revision + 1, Deltas: []proto.ItemDelta{d}}
		h.snapshot.Items[1].Text += d.Text
		h.publishTestWindow(patch, h.snapshot.Items)
		got := receiveWindowPatch(t, early)
		require.Thatf(t, slices.Equal(got.Deltas, patch.Deltas) && got.Items == nil && proto.ApplyPatch(&complete, got), "patch %d lost complete tail", i+1)
		require.That(t, complete.Items[len(complete.Items)-1].Text == h.snapshot.Items[1].Text, "client and source transcripts differ")
		if late != nil {
			marker := receiveWindowPatch(t, late)
			require.That(t, len(marker.Deltas) == 0 && proto.ApplyPatch(&deferred, marker) && deferred.Items[len(deferred.Items)-1].DeferredBytes == h.itemSize(1),
				"expected updated marker for late subscriber")
		}
		if i == 2 {
			late, deferred = h.attachTestWindow(defaultHistoryBytes, false)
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
	var h handle
	h.snapshot = proto.Snapshot{Revision: 2, Items: items}
	h.creation = &sessionCreation{}
	patch := proto.Patch{Session: "test", Revision: 2,
		Meta:   &proto.SessionMeta{SwitchState: "blocked", Dialogs: []proto.Dialog{{ID: "question", BindingEpoch: 1}}},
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
		for range 4 {
			p := &peer{ctx: t.Context(), out: make(chan outgoing, 1)}
			if h.creation.creator == nil {
				h.creation.creator = p
			}
			w := window
			w.chunk = []byte("previous revision")
			subs[p] = &w
			single := window
			h.subs = map[*peer]*transcriptWindow{p: &single}
			h.emitProjectedPatch(patch, false)
			want[p] = (<-p.out).data
		}
	}
	h.subs = subs
	h.emitProjectedPatch(patch, false)
	for p, w := range subs {
		require.Thatf(t, bytes.Equal((<-p.out).data, want[p]) && w.chunk == nil, "fanout changed wire bytes or retained stale chunk: %+v", w)
		if w.budget == minHistoryBytes {
			require.That(t, w.fullTailEnd == 0 && w.fullTailID == "", "reset retained a tail")
		} else {
			require.That(t, w.fullTailEnd == len(items) && w.fullTailID == "tail", "replacement lost its tail")
		}
	}
}

func TestWindowPatchSizeAndDefaultSubscriber(t *testing.T) {
	h := handle{subs: map[*peer]*transcriptWindow{}}
	h.snapshot = proto.Snapshot{Revision: 1, Items: []view.Item{{ID: "a", Role: "assistant"}}}
	w, _ := h.attachTestWindow(minHistoryBytes, false)
	standard, _ := h.attachTestWindow(0, false)
	h.itemSize(0)
	for _, d := range []proto.ItemDelta{{Index: 0, ID: "a", Text: "<&", Thinking: "\n"}, {Index: 0, ID: "a", Text: strings.Repeat("<", 196)}, {Index: 0, ID: "a", Text: "!"}} {
		next := slices.Clone(h.snapshot.Items)
		next[0].Text += d.Text
		next[0].Thinking += d.Thinking
		p := proto.Patch{Session: "s", Revision: h.snapshot.Revision + 1, Deltas: []proto.ItemDelta{d}}
		h.publishTestWindow(p, next)
		size, want := h.itemSize(0), len(marshal(next[0]))
		require.Thatf(t, size == want, "size=%d, want %d", size, want)
		full, window := receiveWindowPatch(t, standard), receiveWindowPatch(t, w)
		require.That(t, len(full.Deltas) == 1 && full.Deltas[0] == d, "default window lost a fitting delta")
		if want+2 > minHistoryBytes {
			require.That(t, window.Items != nil && window.Items.Items[0].DeferredBytes == want && len(window.Deltas) == 0, "oversized delta or missing marker")
		} else if len(window.Deltas) != 1 {
			t.Fatal("expected ordinary delta")
		}
	}
	// Replacing only the oversized final item refreshes its marker.
	p := proto.Patch{Session: "s", Revision: h.snapshot.Revision + 1, Items: &proto.ItemsPatch{Start: 0, Items: h.snapshot.Items}}
	h.publishTestWindow(p, h.snapshot.Items)
	res := receiveWindowPatch(t, w)
	require.That(t, !res.WindowReset && res.Items != nil && res.Items.Items[0].DeferredBytes == h.itemSize(0), res)
	res = receiveWindowPatch(t, standard)
	require.That(t, !res.WindowReset && res.Items != nil && bytes.Equal(marshal(res.Items.Items), marshal(h.snapshot.Items)), res)
	// The marker and a second item each fit on their own but exceed the
	// budget together, so only the smaller window must reset.
	next := append(slices.Clone(h.snapshot.Items), view.Item{ID: "b", Role: "user", Text: strings.Repeat("b", minHistoryBytes-60)})
	p = proto.Patch{Session: "s", Revision: h.snapshot.Revision + 1, Items: &proto.ItemsPatch{Start: 0, Items: next}}
	h.publishTestWindow(p, next)
	res = receiveWindowPatch(t, w)
	require.That(t, res.WindowReset && res.Revision == p.Revision && res.Items == nil, res)
	res = receiveWindowPatch(t, standard)
	require.That(t, res.Items != nil && !res.WindowReset && bytes.Equal(marshal(res.Items.Items), marshal(next)), "default window lost a fitting replacement")
}

func TestWindowRollingStreamReplacement(t *testing.T) {
	var items []view.Item
	for i := range streamRows {
		items = append(items, view.Item{ID: fmt.Sprint(i), Role: "assistant", Text: fmt.Sprintf("progress %d", i)})
	}
	var h handle
	h.snapshot = proto.Snapshot{Revision: 1, Items: items}
	snap := h.snapshot
	w := h.subscribeWindow(&snap, proto.SessionRef{MaxBytes: defaultHistoryBytes, LazyToolDetails: true})
	// A trim replaces more than an initial page, but still fits the byte budget.
	next := append(slices.Clone(items[streamRows/4:]), view.Item{ID: "latest", Role: "assistant", Text: "latest"})
	p := proto.Patch{Revision: 2, Items: &proto.ItemsPatch{Items: next}}
	h.snapshot.Items, h.snapshot.Revision = next, p.Revision
	require.That(t, !h.prepareWindowPatch(&p, w), "expanded the ordinary patch limit")
	h.routes.stream.rows = make([]driver.Event, len(next))
	require.That(t, h.prepareWindowPatch(&p, w), "rolling the stream required a new subscription")
	require.That(t, proto.ApplyPatch(&snap, p) && bytes.Equal(marshal(snap.Items), marshal(next[snap.ItemBase:])), "stale tail")
}

func TestWindowOversizedRunningToolReplacement(t *testing.T) {
	prefix := []view.Item{{ID: "u", Role: "user", Text: "hi"}, {ID: "a", Role: "assistant", Text: "done"}}
	h := handle{subs: map[*peer]*transcriptWindow{}}
	h.snapshot = proto.Snapshot{Revision: 1, Items: prefix}
	lazy, lazySnap := h.attachTestWindow(defaultHistoryBytes, true)
	plain, plainSnap := h.attachTestWindow(0, false)
	wide, wideSnap := h.attachTestWindow(maxHistoryBytes, false)
	step := func(next []view.Item) proto.Patch {
		p := proto.Patch{Session: "s", Revision: h.snapshot.Revision + 1}
		diffItems(&p, h.snapshot.Items, next)
		h.publishTestWindow(p, next)
		got := receiveWindowPatch(t, wide)
		require.That(t, !got.WindowReset && proto.ApplyPatch(&wideSnap, got) && bytes.Equal(marshal(wideSnap.Items), marshal(next)), "wide window changed a fitting tool")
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

func TestWindowDeferredPreviewRoom(t *testing.T) {
	text := strings.Repeat("x", 1020)
	items := []view.Item{
		{ID: "u", Role: "user", Text: text + "界"},
		{ID: "a", Role: "assistant", Text: "界" + text},
		{ID: "t", Role: "toolResult", Text: "\x1b[31m<&>\x1b[0m"},
	}
	h := handle{snapshot: proto.Snapshot{Items: items}, deferredItems: map[string]session.DeferredItem{
		"u": {}, "a": {ExtraBytes: 5000}, "t": {ExtraBytes: 10},
	}}
	before := marshal(items)
	want := []view.Item{
		{ID: "u", Role: "user", DeferredBytes: len(marshal(items[0])), Text: text + "…"},
		{ID: "a", Role: "assistant", DeferredBytes: len(marshal(items[1])) + 5000, Text: "…" + text},
		{ID: "t", Role: "toolResult", DeferredBytes: len(marshal(items[2])) + 10, Text: "<&>"},
	}
	// Only the spare bytes can be spent, newest first, including JSON escapes.
	for i := range want {
		budget := len(marshal(want))
		page := h.historyPage(len(items), budget, &transcriptWindow{budget: budget})
		require.That(t, bytes.Equal(marshal(page.Items), marshal(want)), "exact fit", i)
		want[i].Text = ""
		page = h.historyPage(len(items), budget-1, &transcriptWindow{budget: budget - 1})
		require.That(t, bytes.Equal(marshal(page.Items), marshal(want)), "one byte short", i)
	}
	require.That(t, bytes.Equal(before, marshal(h.snapshot.Items)), "changed shared snapshot")
}

func TestWindowLiveDeferredPreviews(t *testing.T) {
	large := strings.Repeat("中文<>&", 10000)
	var h handle
	h.snapshot = proto.Snapshot{Revision: 1, Items: []view.Item{
		{ID: "u", Role: "user", Text: "my request" + large},
		{ID: "t", Role: "thinking", Text: large, Thinking: large},
		{ID: "a", Role: "assistant", Text: large + "initial"},
	}}
	peer, snap := h.attachTestWindow(defaultHistoryBytes, true)
	require.That(t, len(snap.Items) == 3 && strings.HasPrefix(snap.Items[0].Text, "my request") && strings.HasSuffix(snap.Items[2].Text, "initial"), "subscription omitted preview")
	require.That(t, snap.Items[1].Text == "" && snap.Items[1].Thinking == "", "preview exposed thinking")
	for _, text := range []string{"more", "corrected", "latest"} {
		next := slices.Clone(h.snapshot.Items)
		if text == "corrected" {
			next[2].Text = large
		}
		next[2].Text += text
		patch := proto.Patch{Revision: h.snapshot.Revision + 1}
		diffItems(&patch, h.snapshot.Items, next)
		h.publishTestWindow(patch, next)
		p := receiveWindowPatch(t, peer)
		require.That(t, proto.ApplyPatch(&snap, p) && len(p.Deltas) == 0 && len(marshal(p.Items.Items)) <= defaultHistoryBytes)
		it := snap.Items[2]
		require.That(t, it.DeferredBytes == h.itemSize(2) && strings.HasSuffix(it.Text, text) && !strings.Contains(it.Text, "�") && len(it.Text) <= 1024, "stale or broken preview")
	}
}

func TestWindowDeferredControlStrings(t *testing.T) {
	padding := strings.Repeat("x", defaultHistoryBytes)
	hidden := strings.Repeat("hidden", 200)
	var h handle
	h.snapshot = proto.Snapshot{Revision: 1, Items: []view.Item{
		{ID: "a", Role: "assistant", Text: padding + "\x1b]0;" + hidden + "\aok"},
		{ID: "u", Role: "user", Text: "question\x1b]0;" + hidden + "\a" + padding},
		{ID: "t", Role: "tool", Running: true, Text: padding + "\u009d0;" + hidden + "\u009cok"},
	}}
	_, snap := h.attachTestWindow(defaultHistoryBytes, true)
	require.That(t, len(snap.Items) == 3)
	for i, it := range snap.Items {
		require.That(t, !strings.Contains(it.Text, "hidden") && !strings.ContainsAny(it.Text, "\x1b\a\u009c\u009d"), "control string exposed", it.ID)
		require.That(t, strings.Contains(h.snapshot.Items[i].Text, hidden) && it.DeferredBytes == h.itemSize(i), "changed original")
	}
	require.That(t, strings.HasSuffix(snap.Items[0].Text, "ok") && strings.HasPrefix(snap.Items[1].Text, "question"))
}

func TestWindowParallelToolProgress(t *testing.T) {
	var h handle
	h.snapshot = proto.Snapshot{Revision: 1, Items: []view.Item{
		{ID: "u", Role: "user", Text: "prompt"},
		{ID: "a", Role: "assistant", Text: "checking"},
		{ID: "job", Role: "tool", Running: true, Text: "starting"},
		{ID: "b", Role: "assistant", Text: "in between"},
		{ID: "other", Role: "tool", Running: true, Text: strings.Repeat("x", 35<<10)},
	}}
	peers := map[*peer]proto.Snapshot{}
	for _, size := range []int{defaultHistoryBytes, defaultHistoryBytes, maxHistoryBytes} {
		p, snap := h.attachTestWindow(size, true)
		peers[p] = snap
	}
	for step := range 4 {
		next := slices.Clone(h.snapshot.Items)
		switch step {
		case 0:
			next[2].Text = strings.Repeat("p", 35<<10)
		case 1:
			next[2].Text += "!"
		case 2:
			next[2].Text = "done"
			next[2].Running, next[2].HasResult = false, true
		case 3:
			next = append(next, view.Item{ID: "c", Role: "assistant", Text: "latest"})
		}
		patch := proto.Patch{Revision: h.snapshot.Revision + 1}
		diffItems(&patch, h.snapshot.Items, next)
		h.publishTestWindow(patch, next)
		for peer, snap := range peers {
			got := receiveWindowPatch(t, peer)
			w := h.subs[peer]
			require.Thatf(t, !got.WindowReset && proto.ApplyPatch(&snap, got), "step %d lost the loaded window (%d bytes)", step, w.budget)
			require.That(t, len(snap.Items) == len(next) && snap.Items[0].Text == "prompt" && snap.Items[1].Text == "checking" && snap.Items[3].Text == "in between" && snap.Items[4].Text == next[4].Text)
			if got.Items != nil {
				require.That(t, len(marshal(got.Items.Items)) <= w.budget)
			}
			job := snap.Items[2]
			switch {
			case step >= 2:
				require.That(t, job.ToolSummary && job.Text == "done" && !job.Running)
			case w.budget == defaultHistoryBytes:
				require.That(t, job.Running && job.ID == "job" && job.DeferredBytes == h.itemSize(2), "stale marker")
				require.That(t, job.Text != "" && strings.HasSuffix(next[2].Text, strings.TrimPrefix(job.Text, "…")), "missing tool progress")
			default:
				require.That(t, job.Text == next[2].Text && job.DeferredBytes == 0, "compacted a fitting window")
			}
			if step == 3 {
				require.That(t, snap.Items[5].Text == "latest")
			}
			peers[peer] = snap
		}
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
	h := handle{subs: map[*peer]*transcriptWindow{}}
	h.snapshot = proto.Snapshot{Revision: 1, Items: []view.Item{
		{ID: "answer", Role: "assistant", Text: "before"}, worker, {ID: "other", Role: "tool", Running: true},
	}}
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 1)}
	snap := h.snapshot
	h.subs[p] = h.subscribeWindow(&snap, proto.SessionRef{MaxBytes: defaultHistoryBytes, LazyToolDetails: true})
	require.That(t, snap.Items[1].DeferredBytes > defaultHistoryBytes)
	for step := range 11 {
		next := slices.Clone(h.snapshot.Items)
		next[0].Text += "!"
		next[1].Text += "progress"
		if step%2 == 0 {
			next[1].EstimatedTokens++ // Whole replacement rather than a text delta.
		}
		patch := proto.Patch{Revision: h.snapshot.Revision + 1}
		diffItems(&patch, h.snapshot.Items, next)
		h.publishTestWindow(patch, next)
		got := receiveWindowPatch(t, p)
		require.Thatf(t, !got.WindowReset && proto.ApplyPatch(&snap, got), "progress %d required resubscription", step)
		page := h.historyPage(len(next), defaultHistoryBytes, h.subs[p])
		require.That(t, bytes.Equal(marshal(snap.Items), marshal(page.Items)), "window differs from fresh subscription")
		require.That(t, snap.Items[1].DeferredBytes == len(marshal(next[1])) && len(next[1].Details) > defaultHistoryBytes)
	}
}
