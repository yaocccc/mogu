package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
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
					if !bytes.Equal(marshal(orig), marshal(v)) {
						t.Fatal("item reordered or lost")
					}
				} else if v.DeferredBytes != len(marshal(orig)) || v.Role != orig.Role || len(marshal(orig))+2 <= budget {
					t.Fatal("incorrect marker")
				}
			}
			before = p.ItemBase
		}
	}
	if pageBudget(1) != minHistoryBytes || pageBudget(1<<30) != maxHistoryBytes {
		t.Fatal("unbounded page")
	}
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
		if size == 40 && len(older.Items) != 256 {
			t.Fatalf("short items still capped at %d", len(older.Items))
		}
	}
}

func receiveWindowPatch(t *testing.T, p *peer) proto.Patch {
	t.Helper()
	var f proto.Frame
	var patch proto.Patch
	if err := json.Unmarshal((<-p.out).data, &f); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(f.Data, &patch); err != nil {
		t.Fatal(err)
	}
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
		if complete.Items[len(complete.Items)-1].Text != h.snapshot.Items[1].Text {
			t.Fatal("client and source transcripts differ")
		}
		if late != nil {
			marker := receiveWindowPatch(t, late)
			if len(marker.Deltas) != 0 || !proto.ApplyPatch(&deferred, marker) || deferred.Items[len(deferred.Items)-1].DeferredBytes != h.itemSize(1) {
				t.Fatal("expected updated marker for late subscriber")
			}
		}
		if i == 2 {
			late, deferred = subscribe()
			if deferred.Items[len(deferred.Items)-1].DeferredBytes == 0 {
				t.Fatal("expected initial marker for late subscriber")
			}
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
		if len(full.Deltas) != 1 || full.Deltas[0] != d {
			t.Fatal("legacy patch changed")
		}
		if want+2 > minHistoryBytes {
			if window.Items == nil || window.Items.Items[0].DeferredBytes != want || len(window.Deltas) != 0 {
				t.Fatal("oversized delta or missing marker")
			}
		} else if len(window.Deltas) != 1 {
			t.Fatal("expected ordinary delta")
		}
	}
	p := proto.Patch{Session: "s", Revision: h.snapshot.Revision + 1, Items: &proto.ItemsPatch{Start: 0, Items: h.snapshot.Items}}
	h.emitPatch(p)
	if res := receiveWindowPatch(t, w); !res.WindowReset || res.Revision != p.Revision || res.Items != nil {
		t.Fatal(res)
	}
	if res := receiveWindowPatch(t, legacy); res.Items == nil || res.WindowReset {
		t.Fatal("legacy reset")
	}
}
