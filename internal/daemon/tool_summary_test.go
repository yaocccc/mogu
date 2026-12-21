package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func summaryRequest(t *testing.T, h *handle, p *peer, method string, params, result any) {
	t.Helper()
	h.request(p, testSessionCall(t, proto.Frame{ID: 1, Method: method, Params: marshal(params)}))
	var f proto.Frame
	err := json.Unmarshal((<-p.out).data, &f)
	require.Thatf(t, err == nil && f.Error == nil, "%s: %v %v", method, err, f.Error)
	require.NoError(t, json.Unmarshal(f.Result, result))
}

func TestLazyToolDetailsWindowAndChunks(t *testing.T) {
	large := strings.Repeat("中", 100<<10)
	items := []view.Item{
		{ID: "question", Role: "user", Text: "question"},
		{ID: "a", Role: "tool", ToolID: "call", ToolName: "bash", Arguments: marshal(map[string]string{"command": "pwd"}),
			HasResult: true, Text: large + "hidden output", Thinking: "hidden thinking", Details: marshal("hidden details"),
			Images: []view.Image{{Data: "hidden attachment", MimeType: "image/png"}}, MessageIndex: 2, EstimatedTokens: 10000, Error: true, Source: "codex"},
		{ID: "b", Role: "tool", ToolName: "fileChange", Arguments: json.RawMessage(`[{"path":"src/main.go","diff":"` + large + `"}]`), HasResult: true},
		{ID: "c", Role: "toolResult", ToolName: "worker", Arguments: json.RawMessage(`{"tasks":[{"name":"hidden task"}]}`), Details: marshal(large), HasResult: true},
		{ID: "answer", Role: "assistant", Text: "answer"},
	}
	h := handle{s: &Server{}, subs: map[*peer]*transcriptWindow{}}
	h.snapshot = proto.Snapshot{Revision: 10, Items: items}
	p := &peer{ctx: context.Background(), out: make(chan outgoing, 1)}
	var snap proto.Snapshot
	summaryRequest(t, &h, p, proto.MethodSessionSubscribe, map[string]any{"maxBytes": 2048, "lazyToolDetails": true, "unknownOption": true}, &snap)
	require.That(t, snap.ItemBase == 0 && len(snap.Items) == len(items) && len(marshal(snap.Items)) <= 2048 &&
		!bytes.Contains(marshal(snap.Items), []byte("hidden")), "window lost the conversation, leaked tool content, or exceeded its budget")
	require.That(t, snap.Items[0].Text == "question" && snap.Items[4].Text == "answer", "non-tool content changed")
	for i, hint := range []string{"pwd", "src/main.go", "tasks: …"} {
		v := snap.Items[i+1]
		require.Thatf(t, v.ToolSummary && v.DeferredBytes == 0 && v.ToolHint == hint && v.Arguments == nil && v.Details == nil &&
			v.Images == nil && v.Thinking == "", "bad summary at %d", i+1)
		_, ok := h.itemSizes[i+1]
		require.That(t, !ok, "summary paged using full encoded size")
	}
	if v := snap.Items[1]; !v.Error || !v.HasResult || v.MessageIndex != 2 || v.EstimatedTokens != 10000 || v.ToolID != "call" || v.Source != "codex" || v.ID != "a" || !strings.HasPrefix(v.Text, "中") || len(v.Text) > 260 {
		t.Fatal("lost status, identity or output preview")
	}
	var page proto.SessionHistoryPage
	summaryRequest(t, &h, p, proto.MethodSessionHistory, proto.SessionHistoryParams{Before: 4, Revision: 10, MaxBytes: maxHistoryBytes}, &page)
	require.That(t, page.ItemBase == 0 && bytes.Equal(marshal(page.Items), marshal(snap.Items[:4])), "history did not use the subscription projection")
	checkChunks := func(i int) {
		t.Helper()
		var got []byte
		for {
			var chunk proto.SessionItemChunk
			summaryRequest(t, &h, p, proto.MethodSessionItemChunk, proto.SessionItemChunkParams{Index: i, Offset: len(got), Revision: 10}, &chunk)
			require.That(t, chunk.Revision == 10 && len(chunk.Data) <= itemChunkBytes && chunk.Next > len(got) && chunk.Next == len(got)+len(chunk.Data), "invalid chunk")
			got = append(got, chunk.Data...)
			if chunk.Done {
				break
			}
		}
		require.Thatf(t, bytes.Equal(got, marshal(items[i])), "chunked original lost fields for item %d", i)
	}
	for i := 1; i <= 3; i++ {
		checkChunks(i)
	}
	var plain proto.Snapshot
	summaryRequest(t, &h, p, proto.MethodSessionSubscribe, proto.SessionRef{MaxBytes: 2048}, &plain)
	require.That(t, len(plain.Items) >= 2 && plain.Items[len(plain.Items)-2].DeferredBytes != 0, "missing oversized marker")
	var implicit proto.Snapshot
	summaryRequest(t, &h, p, proto.MethodSessionSubscribe, proto.SessionRef{LazyToolDetails: true}, &implicit)
	require.That(t, bytes.Equal(marshal(implicit.Items), marshal(snap.Items)), "default window ignored lazy details")
	var standard proto.Snapshot
	summaryRequest(t, &h, p, proto.MethodSessionSubscribe, proto.SessionRef{}, &standard)
	require.That(t, standard.ItemBase == 0 && len(standard.Items) == len(items) && len(marshal(standard.Items)) <= defaultHistoryBytes, "unbounded default window")
	require.That(t, bytes.Equal(marshal(standard.Items[0]), marshal(items[0])) && bytes.Equal(marshal(standard.Items[4]), marshal(items[4])), "default window changed non-tool items")
	for i := 1; i <= 3; i++ {
		require.That(t, standard.Items[i].DeferredBytes == len(marshal(items[i])), "incorrect default window marker")
		checkChunks(i)
	}
}

func TestLazyToolSummaryMinimumBudget(t *testing.T) {
	v := view.Item{Role: "tool", ID: "id", ToolName: "bash", Text: strings.Repeat("<", 2000), Arguments: marshal(map[string]string{"command": strings.Repeat("<", 2000)})}
	for _, id := range []string{"id", strings.Repeat("<", 2000)} {
		v.ID = id
		s, n := toolSummary(v, minHistoryBytes)
		require.That(t, s.ToolSummary && s.DeferredBytes == 0 && n == len(marshal(s)) && n+2 <= minHistoryBytes && s.Text != "" &&
			s.ToolHint != "", "escaped content would force automatic loading")
	}
	hint := toolHint(marshal(map[string]string{"command": strings.Repeat("界", 10000)}))
	require.That(t, utf8.ValidString(hint) && strings.HasPrefix(hint, "界") && strings.HasSuffix(hint, "…"), "expected a bounded command prefix")
}

func TestLazyToolLiveMixedSubscribers(t *testing.T) {
	tool := view.Item{ID: "tool", Role: "tool", ToolName: "bash", Running: true, Arguments: json.RawMessage(`{"command":"ls"}`), Text: "work"}
	h := handle{s: &Server{}, subs: map[*peer]*transcriptWindow{}}
	h.snapshot = proto.Snapshot{Revision: 1, Items: []view.Item{tool}}
	meta := proto.SessionMeta{Dialogs: []proto.Dialog{{ID: "question", BindingEpoch: 3}}}
	clients := map[*peer]*proto.Snapshot{}
	requests := map[*peer]proto.SessionRef{}
	for _, budget := range []int{minHistoryBytes, defaultHistoryBytes, 0} {
		for _, lazy := range []bool{true, false} {
			p := &peer{ctx: context.Background(), out: make(chan outgoing, 1)}
			opts := proto.SessionRef{MaxBytes: budget, LazyToolDetails: lazy}
			requests[p] = opts
			var snap proto.Snapshot
			summaryRequest(t, &h, p, proto.MethodSessionSubscribe, opts, &snap)
			require.That(t, bytes.Equal(marshal(snap.Items[0]), marshal(tool)), "running tool summarized")
			clients[p] = &snap
		}
	}
	publish := func(patch proto.Patch) {
		t.Helper()
		patch.Revision, patch.Meta = h.snapshot.Revision+1, &meta
		h.advanceItemSizes(patch, 1, h.snapshot.Items)
		h.snapshot.Revision = patch.Revision
		h.emitPatch(patch)
		for p, snap := range clients {
			got := receiveWindowPatch(t, p)
			require.That(t, proto.ApplyPatch(snap, got) && len(snap.Meta.Dialogs) == 1 && snap.Meta.Dialogs[0].ID == "question" &&
				snap.Meta.Dialogs[0].BindingEpoch == 3, "unusable patch or lost dialog binding")
			v, opts := snap.Items[0], requests[p]
			if !tool.Running && opts.LazyToolDetails {
				require.That(t, len(got.Deltas) == 0 && v.ToolSummary && v.DeferredBytes == 0 && v.ToolHint == "ls" && v.Details == nil &&
					!strings.Contains(v.Text, "secret"), "tool replacement or delta leaked details")
			} else if !tool.Running && opts.MaxBytes == minHistoryBytes {
				require.That(t, len(got.Deltas) == 0 && !v.ToolSummary && v.DeferredBytes == len(marshal(tool)), "missing or stale tool marker")
			} else if !bytes.Equal(marshal(v), marshal(tool)) {
				t.Fatal("fitting or running tool changed")
			}
		}
	}
	tool.Text += "ing"
	h.snapshot.Items[0] = tool
	publish(proto.Patch{Deltas: []proto.ItemDelta{{ID: tool.ID, Text: "ing"}}})
	tool.Running, tool.HasResult = false, true
	tool.Text, tool.Details = strings.Repeat("a", 40<<10), marshal("secret")
	h.snapshot.Items[0] = tool
	publish(proto.Patch{Items: &proto.ItemsPatch{Items: h.snapshot.Items}})
	tool.Text += "secret"
	h.snapshot.Items[0] = tool
	publish(proto.Patch{Deltas: []proto.ItemDelta{{ID: tool.ID, Text: "secret"}}})
}
