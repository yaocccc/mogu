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
	if err := json.Unmarshal((<-p.out).data, &f); err != nil || f.Error != nil {
		t.Fatalf("%s: %v %v", method, err, f.Error)
	}
	require.NoError(t, json.Unmarshal(f.Result, result))
}

func TestLazyToolDetailsWindowAndChunks(t *testing.T) {
	large := strings.Repeat("中", 100<<10)
	items := []view.Item{
		{ID: "question", Role: "user", Text: "question"},
		{ID: "a", Role: "tool", ToolID: "call", ToolName: "bash", Arguments: marshal(map[string]string{"command": "pwd"}),
			HasResult: true, Text: large + "hidden output", Thinking: "hidden thinking", Details: marshal("hidden details"),
			Images: []view.Image{{Data: "hidden attachment", MimeType: "image/png"}}, MessageIndex: 2, EstimatedTokens: 10000, Error: true, Source: "codex", SegmentID: "seg"},
		{ID: "b", Role: "tool", ToolName: "fileChange", Arguments: json.RawMessage(`[{"path":"src/main.go","diff":"` + large + `"}]`), HasResult: true},
		{ID: "c", Role: "toolResult", ToolName: "worker", Arguments: json.RawMessage(`{"tasks":[{"name":"hidden task"}]}`), Details: marshal(large), HasResult: true},
		{ID: "answer", Role: "assistant", Text: "answer"},
	}
	h := handle{s: &Server{}, snapshot: proto.Snapshot{Revision: 10, Items: items}, subs: map[*peer]*transcriptWindow{}}
	p := &peer{ctx: context.Background(), out: make(chan outgoing, 1)}
	var snap proto.Snapshot
	summaryRequest(t, &h, p, proto.MethodSessionSubscribe, map[string]any{"maxBytes": 2048, "lazyToolDetails": true, "unknownOption": true}, &snap)
	if snap.ItemBase != 0 || len(snap.Items) != len(items) || len(marshal(snap.Items)) > 2048 || bytes.Contains(marshal(snap.Items), []byte("hidden")) {
		t.Fatal("window lost the conversation, leaked tool content, or exceeded its budget")
	}
	require.That(t, snap.Items[0].Text == "question" && snap.Items[4].Text == "answer", "non-tool content changed")
	for i, hint := range []string{"pwd", "src/main.go", "tasks: …"} {
		v := snap.Items[i+1]
		if !v.ToolSummary || v.DeferredBytes != 0 || v.ToolHint != hint || v.Arguments != nil || v.Details != nil || v.Images != nil || v.Thinking != "" {
			t.Fatalf("bad summary at %d", i+1)
		}
		if _, ok := h.itemSizes[i+1]; ok {
			t.Fatal("summary paged using full encoded size")
		}
	}
	if v := snap.Items[1]; !v.Error || !v.HasResult || v.MessageIndex != 2 || v.EstimatedTokens != 10000 || v.ToolID != "call" || v.Source != "codex" || v.SegmentID != "seg" || !strings.HasPrefix(v.Text, "中") || len(v.Text) > 260 {
		t.Fatal("lost status, identity or output preview")
	}
	var page proto.SessionHistoryPage
	summaryRequest(t, &h, p, proto.MethodSessionHistory, proto.SessionHistoryParams{Before: 4, Revision: 10, MaxBytes: maxHistoryBytes}, &page)
	require.That(t, page.ItemBase == 0 && bytes.Equal(marshal(page.Items), marshal(snap.Items[:4])), "history did not use the subscription projection")
	for i := 1; i <= 3; i++ {
		var got []byte
		for {
			var chunk proto.SessionItemChunk
			summaryRequest(t, &h, p, proto.MethodSessionItemChunk, proto.SessionItemChunkParams{Index: i, Offset: len(got), Revision: 10}, &chunk)
			require.That(t, chunk.Revision == 10 && chunk.Next > len(got) && chunk.Next == len(got)+len(chunk.Data), "invalid chunk")
			got = append(got, chunk.Data...)
			if chunk.Done {
				break
			}
		}
		require.Thatf(t, bytes.Equal(got, marshal(items[i])), "chunked original lost fields for item %d", i)
	}
	var old proto.Snapshot
	summaryRequest(t, &h, p, proto.MethodSessionSubscribe, proto.SessionRef{MaxBytes: 2048}, &old)
	require.That(t, len(old.Items) >= 2 && old.Items[len(old.Items)-2].DeferredBytes != 0, "old window no longer receives oversized markers")
	var full proto.Snapshot
	summaryRequest(t, &h, p, proto.MethodSessionSubscribe, proto.SessionRef{LazyToolDetails: true}, &full)
	require.That(t, bytes.Equal(marshal(full.Items), marshal(items)), "non-window subscription changed")
}

func TestLazyToolSummaryMinimumBudget(t *testing.T) {
	v := view.Item{Role: "tool", ID: "id", ToolName: "bash", Text: strings.Repeat("<", 2000), Arguments: marshal(map[string]string{"command": strings.Repeat("<", 2000)})}
	for _, id := range []string{"id", strings.Repeat("<", 2000)} {
		v.ID = id
		s, n := toolSummary(v, minHistoryBytes)
		if !s.ToolSummary || s.DeferredBytes != 0 || n != len(marshal(s)) || n+2 > minHistoryBytes || s.Text == "" || s.ToolHint == "" {
			t.Fatal("escaped content would force automatic loading")
		}
	}
	hint := toolHint(marshal(map[string]string{"command": strings.Repeat("界", 10000)}))
	require.That(t, utf8.ValidString(hint) && strings.HasPrefix(hint, "界") && strings.HasSuffix(hint, "…"), "expected a bounded command prefix")
}

func TestLazyToolLiveMixedSubscribers(t *testing.T) {
	tool := view.Item{ID: "tool", Role: "tool", ToolName: "bash", Running: true, Arguments: json.RawMessage(`{"command":"ls"}`), Text: "work"}
	h := handle{s: &Server{}, snapshot: proto.Snapshot{Revision: 1, Items: []view.Item{tool}}, subs: map[*peer]*transcriptWindow{}}
	h.routes.dialogs = map[string]*routeDialog{"private": {}}
	meta := proto.SessionMeta{Dialogs: []proto.Dialog{{ID: "private"}}}
	clients := map[*peer]*proto.Snapshot{}
	for _, opts := range []proto.SessionRef{{MaxBytes: minHistoryBytes, LazyToolDetails: true}, {MaxBytes: defaultHistoryBytes}, {}} {
		for _, enabled := range []bool{true, false} {
			p := &peer{ctx: context.Background(), out: make(chan outgoing, 1)}
			p.logical.Store(enabled)
			p.routes.Store(enabled)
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
			require.That(t, proto.ApplyPatch(snap, got) && (len(snap.Meta.Dialogs) != 0) == p.nativeDialogsEnabled(), "unusable patch or mixed dialog visibility")
			v := snap.Items[0]
			if w := h.subs[p]; w != nil && w.lazyToolDetails && !tool.Running {
				if len(got.Deltas) != 0 || !v.ToolSummary || v.DeferredBytes != 0 || v.ToolHint != "ls" || v.Details != nil || strings.Contains(v.Text, "secret") {
					t.Fatal("tool replacement or delta leaked details")
				}
			} else if !bytes.Equal(marshal(v), marshal(tool)) {
				t.Fatal("legacy or running tool changed")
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
