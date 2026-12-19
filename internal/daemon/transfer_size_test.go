package daemon

import (
	"errors"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestHandoffWindowItemSizes(t *testing.T) {
	h := &handle{}
	update := func(p proto.Patch, next []view.Item) {
		t.Helper()
		p.Revision = h.snapshot.Revision + 1
		h.advanceItemSizes(p, len(h.snapshot.Items), next)
		h.snapshot.Revision = p.Revision
		h.snapshot.Items = next
		// Measure newly visible items, and verify that previously cached
		// entries match the actual JSON even after escaped deltas.
		for i, item := range next {
			require.Thatf(t, h.itemSize(i) == len(marshal(item)), "revision %d item %d", p.Revision, i)
		}
		require.That(t, len(h.itemSizes) == len(next), "stale cached sizes", h.itemSizes)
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

func TestTransferReasonOnlyKnownCodes(t *testing.T) {
	for _, r := range []handoff.Reason{handoff.UnsafeCredentials, handoff.UnsafeText, "handoff_model_unconfirmed", "handoff_model_window_unconfirmed", "handoff_model_text_input_unconfirmed", "handoff_image_readback_unsupported"} {
		got := transferReason(errors.Join(errors.New("private"), r))
		require.That(t, got == string(r), got)
	}
	require.That(t, transferReason(handoff.ErrBudget) == "handoff_budget" &&
		transferReason(errors.New("private")) == "handoff_unverified", "incorrect fallback")
}
