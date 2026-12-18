package daemon

import (
	"errors"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
	"testing"
)

// requireTrackedSizes checks incremental accounting directly, without
// fullTimelineFits, which would silently recount an untracked or stale state.
func requireTrackedSizes(t *testing.T, h *handle) {
	t.Helper()
	require.Thatf(t, h.sizeTracked && h.sizeRevision == h.snapshot.Revision,
		"tracking lost: tracked %v at revision %d, snapshot revision %d", h.sizeTracked, h.sizeRevision, h.snapshot.Revision)
	require.Thatf(t, len(h.itemSizes) == len(h.snapshot.Items), "revision %d: %d cached sizes for %d items", h.sizeRevision, len(h.itemSizes), len(h.snapshot.Items))
	total := 0
	for i, v := range h.snapshot.Items {
		n := len(marshal(v))
		got, ok := h.itemSizes[i]
		require.Thatf(t, ok && got == n, "revision %d item %d: cached size %d (%v) want %d", h.sizeRevision, i, got, ok, n)
		total += n
	}
	require.Thatf(t, h.encodedItems == total, "revision %d: incremental bytes %d want %d", h.sizeRevision, h.encodedItems, total)
}

func TestSegmentSizeMatchesSnapshotRevision(t *testing.T) {
	h := &handle{}
	require.That(t, h.fullTimelineFits())
	requireTrackedSizes(t, h)
	update := func(p proto.Patch, next []view.Item) {
		t.Helper()
		p.Revision = h.snapshot.Revision + 1
		h.advanceItemSizes(p, len(h.snapshot.Items), next)
		h.snapshot.Revision = p.Revision
		h.snapshot.Items = next
		requireTrackedSizes(t, h)
	}
	items := []view.Item{{ID: "first", Role: "assistant"}, {ID: "second", Role: "assistant", Text: "old"}}
	update(proto.Patch{Items: &proto.ItemsPatch{Items: items}}, items)
	items[0].Thinking = "<escaped>\n"
	items[1].Text += "\"&"
	update(proto.Patch{Deltas: []proto.ItemDelta{{Index: 0, Thinking: items[0].Thinking}, {Index: 1, Text: "\"&"}}}, items)
	items[0].Text = "你好"
	items[1] = view.Item{ID: "replacement", Role: "tool", Running: true}
	update(proto.Patch{Deltas: []proto.ItemDelta{{Index: 0, Text: "你好"}}, Items: &proto.ItemsPatch{Start: 1, Items: items[1:]}}, items)
	update(proto.Patch{Items: &proto.ItemsPatch{Start: 1}}, items[:1])
	update(proto.Patch{}, items[:1])
}

func TestSegmentSizeRecountsAfterRevisionGap(t *testing.T) {
	items := []view.Item{{ID: "first", Role: "assistant", Text: "a"}, {ID: "second", Role: "assistant", Text: "b"}}
	h := &handle{}
	h.snapshot = proto.Snapshot{Revision: 4, Items: items}
	require.That(t, h.fullTimelineFits())
	requireTrackedSizes(t, h)
	// Revision 5 rewrote item 0 but was never metered; revision 6 only appends to item 1.
	items[0].Text = "rewritten while unmetered"
	items[1].Text += " appended"
	h.advanceItemSizes(proto.Patch{Revision: 6, Deltas: []proto.ItemDelta{{Index: 1, Text: " appended"}}}, len(items), items)
	h.snapshot.Revision = 6
	require.That(t, h.fullTimelineFits())
	total := 0
	for _, v := range items {
		total += len(marshal(v))
	}
	require.Thatf(t, h.encodedItems == total && h.sizeRevision == 6 && h.sizeTracked,
		"after gap: bytes %d want %d, revision %d, tracked %v", h.encodedItems, total, h.sizeRevision, h.sizeTracked)
	// Tracking resumes: a contiguous patch stays exact without another recount.
	items[0].Thinking = "next"
	h.advanceItemSizes(proto.Patch{Revision: 7, Deltas: []proto.ItemDelta{{Index: 0, Thinking: "next"}}}, len(items), items)
	h.snapshot.Revision = 7
	requireTrackedSizes(t, h)
}

func TestTransferReasonOnlyKnownCodes(t *testing.T) {
	for _, r := range []handoff.Reason{handoff.UnsafeCredentials, handoff.UnsafeText, "handoff_model_unconfirmed", "handoff_model_window_unconfirmed", "handoff_model_text_input_unconfirmed", "handoff_image_readback_unsupported"} {
		got := transferReason(errors.Join(errors.New("private"), r))
		require.That(t, got == string(r), got)
	}
	require.That(t, transferReason(handoff.ErrBudget) == "handoff_budget" &&
		transferReason(errors.New("private")) == "handoff_unverified", "incorrect fallback")
}
