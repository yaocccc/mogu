package daemon_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestWireTranscriptWindow(t *testing.T) {
	t.Parallel()
	f := setup(t, 0)
	path := filepath.Join(f.agent, "sessions", "--window--", "s.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	var file bytes.Buffer
	enc := json.NewEncoder(&file)
	record := func(v any) {
		require.NoError(t, enc.Encode(v))
	}
	record(map[string]any{"type": "session", "version": 3, "id": "window", "cwd": f.root})
	for i := range 151 {
		text := fmt.Sprintf("turn %03d", i)
		if i == 149 {
			text = strings.Repeat("多<&\n", 20000)
		}
		m := map[string]any{"type": "message", "id": fmt.Sprint(i), "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": text}}}}
		if i > 0 {
			m["parentId"] = fmt.Sprint(i - 1)
		}
		record(m)
	}
	require.NoError(t, os.WriteFile(path, file.Bytes(), 0600))
	w := f.connect(t)
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{File: path})
	sid := opened.Session.Session
	win := w.snapshot(sid)
	// Initial eligibility must not arrive in a second revision between
	// this subscription and reads of its deferred items.
	require.That(t, win.Meta.Actions.Commands && !win.Meta.Actions.Compact && !win.Meta.Actions.CompactInstructions && win.Meta.Actions.Fork, win.Meta.Actions)
	require.Thatf(t, win.ItemBase > 0 && len(win.Items)+win.ItemBase == 151, "wrong default suffix: %d/%d", win.ItemBase, len(win.Items))
	i := slices.IndexFunc(win.Items, func(v view.Item) bool { return v.DeferredBytes > 0 })
	require.That(t, i >= 0, "expected deferred item")
	item, index := win.Items[i], win.ItemBase+i
	require.That(t, index == 149 && item.Role == "user" && item.ID == "149/0", "lost identity", item.ID, index)
	var buf bytes.Buffer
	request := proto.SessionItemChunkParams{Session: sid, Index: index, Revision: win.Revision}
	for {
		chunk := callResult[proto.SessionItemChunk](w, proto.MethodSessionItemChunk, request)
		require.That(t, len(chunk.Data) != 0 && len(chunk.Data) <= 32<<10 && chunk.Next == buf.Len()+len(chunk.Data) && chunk.Revision == win.Revision, "bad chunk")
		buf.Write(chunk.Data)
		request.Offset = chunk.Next
		if chunk.Done {
			break
		}
	}
	original := view.Item{ID: "149/0", Role: "user", MessageIndex: 150, Text: strings.Repeat("多<&\n", 20000)}
	encoded, err := json.Marshal(original)
	require.NoError(t, err)
	require.That(t, bytes.Equal(encoded, buf.Bytes()) && buf.Len() == item.DeferredBytes, "original item did not round trip")
	opts := proto.SessionHistoryParams{Session: sid, Revision: win.Revision, Before: win.ItemBase, MaxBytes: 65536}
	page := callResult[proto.SessionHistoryPage](w, proto.MethodSessionHistory, opts)
	require.That(t, page.ItemBase == 0 && len(page.Items) == win.ItemBase && page.Items[0].ID == "0/0" && page.Items[len(page.Items)-1].ID == fmt.Sprintf("%d/0", win.ItemBase-1), "wrong preceding page")
	opts.Revision++
	w.fails(proto.CodeConflict, proto.MethodSessionHistory, opts)
	request.Revision++
	w.fails(proto.CodeConflict, proto.MethodSessionItemChunk, request)
	request.Revision--
	w.fails(proto.CodeBadRequest, proto.MethodSessionItemChunk, request)
	opts.Revision--
	opts.Before = -1
	w.fails(proto.CodeBadRequest, proto.MethodSessionHistory, opts)
	// Both implicit and explicit budgets retain the same bounded suffix.
	again := callResult[proto.Snapshot](w, proto.MethodSessionSubscribe, proto.SessionRef{Session: sid, MaxBytes: 65536})
	require.That(t, again.ItemBase == win.ItemBase && stringify(again.Items) == stringify(win.Items), "changed window")
}
