package daemon

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func displayRegistry(t *testing.T) *toolview.Registry {
	t.Helper()
	pi, err := toolview.Compile("one", []byte(`{"driver":["pi"],"tool":"inspect","card":{"title":{"path":"details.title"}},"detail":[{"kind":"output"}]}`))
	require.NoError(t, err)
	other, err := toolview.Compile("two", []byte(`{"driver":["codex"],"tool":"inspect","card":{"title":"Other"}}`))
	require.NoError(t, err)
	return toolview.New(pi, other)
}

func TestToolDisplayMixedPeerDeltas(t *testing.T) {
	h := newHandle(&Server{}, "", "/fixture")
	h.extensions.display.registry = displayRegistry(t)
	h.snapshot = proto.Snapshot{Revision: 1, Items: []view.Item{{ID: "i", Role: "tool", ToolName: "inspect", Running: true, Details: json.RawMessage(`{"title":"Preview"}`), Text: "start"}}}
	for _, budget := range []int{0, defaultHistoryBytes} {
		for _, enabled := range []bool{true, false} {
			for range 2 {
				p := &peer{ctx: t.Context(), out: make(chan outgoing, 2)}
				if budget == 0 && !enabled {
					h.subs[p] = nil
				} else {
					h.subs[p] = &transcriptWindow{budget: budget, toolDisplay: enabled}
				}
			}
		}
	}
	before := h.captureSnapshot()
	h.itemSize(0)
	for step := range 2 {
		next := slices.Clone(h.snapshot.Items)
		if step == 0 {
			next[0].Text += " <&>"
		} else {
			next[0].Details = json.RawMessage(`{"title":"Updated"}`)
		}
		patch := proto.Patch{Revision: h.snapshot.Revision + 1}
		diffItems(&patch, h.snapshot.Items, next, nil)
		h.publishTestWindow(patch, next)
		for p, w := range h.subs {
			got := receiveWindowPatch(t, p)
			enabled := w != nil && w.toolDisplay
			if !enabled && step == 0 {
				require.That(t, got.Items == nil && len(got.Deltas) == 1)
				continue
			}
			require.That(t, got.Items != nil && len(got.Deltas) == 0 && !got.WindowReset)
			item := got.Items.Items[0]
			require.That(t, (item.Display != nil) == enabled && item.Text == next[0].Text)
			if enabled {
				require.That(t, item.Display.Detail[0].Text == item.Text && item.Display.Title[0].Text == []string{"Preview", "Updated"}[step])
			}
		}
		require.That(t, next[0].Display == nil && h.itemSize(0) == len(marshal(next[0])))
	}
	require.That(t, before.Items[0].Display == nil && before.Items[0].Text == "start")
}

func TestToolDisplayBudgetAndChunks(t *testing.T) {
	h := newHandle(&Server{}, "", "/fixture")
	h.extensions.display.registry = displayRegistry(t)
	v := view.Item{ID: "tool", ToolName: "inspect", Role: "tool", Details: json.RawMessage(`{"title":"a <&>"}`), Text: strings.Repeat("x", 40000)}
	h.snapshot = proto.Snapshot{Revision: 1, Items: []view.Item{v}}
	for _, enabled := range []bool{true, false} {
		w := &transcriptWindow{budget: minHistoryBytes, toolDisplay: enabled}
		marker, n := h.windowItem(0, w.budget, w)
		require.That(t, n+2 <= w.budget && marker.DeferredBytes > 0 && (marker.Display != nil) == enabled)
		if enabled {
			require.That(t, len(marker.Display.Detail) == 0)
		}
		var encoded []byte
		for {
			chunk, err := h.readItemChunk(w, proto.SessionItemChunkParams{Revision: 1, Offset: len(encoded)})
			require.NoError(t, err)
			encoded = append(encoded, chunk.Data...)
			if chunk.Done {
				break
			}
		}
		full, size := h.windowItem(0, maxHistoryBytes, w)
		require.That(t, size == marker.DeferredBytes && size == len(encoded) && bytes.Equal(marshal(full), encoded))
		require.That(t, (full.Display != nil) == enabled && h.snapshot.Items[0].Display == nil)
	}
	v.Details = marshal(map[string]string{"title": strings.Repeat("x", minHistoryBytes)})
	h.snapshot.Items = []view.Item{v}
	w := &transcriptWindow{toolDisplay: true, lazyToolDetails: true}
	card, n := h.windowItem(0, minHistoryBytes, w)
	require.That(t, card.ToolSummary && card.Display == nil && n+2 <= minHistoryBytes)
}

// Identity accompanies a deferred card only whole and within the budget; the
// card and the original item ID take precedence over tool identifiers.
func TestToolDisplayDeferredIdentity(t *testing.T) {
	h := newHandle(&Server{}, "", "/fixture")
	h.extensions.display.registry = displayRegistry(t)
	big := strings.Repeat("i", 2*minHistoryBytes)
	mid := strings.Repeat("m", 450)
	for _, tc := range []struct {
		id, toolID       string
		wantID, wantTool bool
		enabled, running bool
		wantDisplay      bool
	}{
		{"item", "call", true, true, true, true, true},
		{big, "call", false, true, true, true, true},
		{"item", big, true, false, true, true, true},
		{mid, mid, true, false, true, true, true},
		{"item", "call", true, false, false, true, false},
		{"item", "call", true, true, true, false, true},
	} {
		for _, text := range []string{strings.Repeat("x", 4000), strings.Repeat("<", 100<<10)} {
			v := view.Item{ID: tc.id, ToolID: tc.toolID, ToolName: "inspect", Role: "tool", Running: tc.running, Details: json.RawMessage(`{"title":"T"}`), Text: text}
			h.snapshot = proto.Snapshot{Revision: 1, Items: []view.Item{v}}
			h.itemSizes = nil
			w := &transcriptWindow{budget: minHistoryBytes, toolDisplay: tc.enabled}
			full := v
			if tc.enabled {
				full.Display = h.toolDisplay(v, false)
			}
			marker, n := h.windowItem(0, w.budget, w)
			require.That(t, n+2 <= w.budget && n == len(marshal(marker)) && marker.DeferredBytes == len(marshal(full)), tc.wantID, len(text))
			require.That(t, (marker.ID == v.ID) == tc.wantID && (marker.ID == "" || marker.ID == v.ID), "ID")
			wantDisplay := tc.wantDisplay && (tc.running || full.Display != nil)
			require.That(t, (marker.Display != nil) == wantDisplay && (marker.Display == nil || marker.Display.Detail == nil), "display", tc.running, len(text))
			if wantDisplay {
				require.That(t, marker.ToolName == v.ToolName && (marker.ToolID == v.ToolID) == tc.wantTool && (marker.ToolID == "" || marker.ToolID == v.ToolID), "tool identity")
			} else {
				require.That(t, marker.ToolName == "" && marker.ToolID == "", "unexpected identity")
			}
			var encoded []byte
			for {
				chunk, err := h.readItemChunk(w, proto.SessionItemChunkParams{Revision: 1, Offset: len(encoded)})
				require.NoError(t, err)
				encoded = append(encoded, chunk.Data...)
				if chunk.Done {
					break
				}
			}
			require.That(t, bytes.Equal(encoded, marshal(full)) && h.snapshot.Items[0].Display == nil)
		}
	}
}

func TestToolDisplayTimelineDriverAndSize(t *testing.T) {
	h := newHandle(&Server{}, "", "/fixture")
	h.extensions.display.registry = displayRegistry(t)
	h.timelineMembers = []catalog.Member{{Instance: "first", Key: driver.NativeKey{Kind: "pi"}}, {Instance: "second", Key: driver.NativeKey{Kind: "codex"}}}
	items := []view.Item{{Role: "tool", Source: "first", ToolName: "inspect", Text: "ok"}, {Role: "tool", Source: "second", ToolName: "inspect"}}
	h.snapshot = proto.Snapshot{Revision: 1, Items: items}
	require.That(t, h.fullTimelineFits())
	full := h.projectFull(0, items)
	require.That(t, full[0].Display.Plugin == "one" && full[1].Display.Plugin == "two" && items[0].Display == nil && items[1].Display == nil)
	checkSize := func() {
		t.Helper()
		prefix := h.extensions.display.prefix
		require.That(t, h.encodedItems+prefix[len(prefix)-1] == len(marshal(full))-len(full)-1)
	}
	checkSize()
	next := slices.Clone(items)
	next[1].Source = "first"
	next[1].Text = "new <&>"
	patch := proto.Patch{Revision: 2, Items: &proto.ItemsPatch{Start: 1, Items: next[1:]}}
	h.advanceItemSizes(patch, len(items), next)
	h.snapshot = proto.Snapshot{Revision: 2, Items: next}
	full[1] = h.projectFull(1, next[1:])[0]
	checkSize()
	h.encodedItems = (8 << 20) - 2 - len(items)
	require.That(t, h.fullTimelineFits() && !h.displayTimelineFits())
}
