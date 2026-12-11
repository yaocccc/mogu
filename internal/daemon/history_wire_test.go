package daemon_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func TestWireTranscriptWindow(t *testing.T) {
	f := setup(t, 0)
	path := filepath.Join(f.agent, "sessions", "--window--", "s.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	var file bytes.Buffer
	enc := json.NewEncoder(&file)
	record := func(v any) {
		if err := enc.Encode(v); err != nil {
			t.Fatal(err)
		}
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
	if err := os.WriteFile(path, file.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	w := f.connect(t)
	var opened proto.SessionOpened
	w.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: path}, &opened)
	sid := opened.Session.Session
	full := w.snapshot(sid)
	if len(full.Items) < 151 || full.ItemBase != 0 {
		t.Fatalf("legacy snapshot: %d items", len(full.Items))
	}
	var win proto.Snapshot
	w.call(proto.MethodSessionSubscribe, proto.SessionRef{Session: sid, MaxBytes: 65536}, &win)
	if win.ItemBase <= 0 || len(win.Items)+win.ItemBase != len(full.Items) {
		t.Fatal("wrong suffix")
	}
	var item view.Item
	index := -1
	for i, v := range win.Items {
		if v.DeferredBytes > 0 {
			item = v
			index = win.ItemBase + i
			break
		}
	}
	if index < 0 {
		t.Fatal("expected deferred item")
	}
	if item.Role != full.Items[index].Role || item.ID != full.Items[index].ID {
		t.Fatal("lost identity")
	}
	var buf bytes.Buffer
	request := proto.SessionItemChunkParams{Session: sid, Index: index, Revision: win.Revision}
	for {
		var chunk proto.SessionItemChunk
		w.call(proto.MethodSessionItemChunk, request, &chunk)
		if len(chunk.Data) == 0 || len(chunk.Data) > 32<<10 || chunk.Next != buf.Len()+len(chunk.Data) || chunk.Revision != win.Revision {
			t.Fatal("bad chunk")
		}
		buf.Write(chunk.Data)
		request.Offset = chunk.Next
		if chunk.Done {
			break
		}
	}
	encoded, err := json.Marshal(full.Items[index])
	if err != nil || !bytes.Equal(encoded, buf.Bytes()) || buf.Len() != item.DeferredBytes {
		t.Fatal("original item did not round trip")
	}
	var page proto.SessionHistoryPage
	opts := proto.SessionHistoryParams{Session: sid, Revision: win.Revision, Before: win.ItemBase, MaxBytes: 65536}
	w.call(proto.MethodSessionHistory, opts, &page)
	if page.ItemBase != 0 || len(page.Items) != win.ItemBase || page.Items[0].ID != full.Items[0].ID {
		t.Fatal("wrong preceding page")
	}
	opts.Revision++
	w.fails(proto.CodeConflict, proto.MethodSessionHistory, opts)
	request.Revision++
	w.fails(proto.CodeConflict, proto.MethodSessionItemChunk, request)
	request.Revision--
	w.fails(proto.CodeBadRequest, proto.MethodSessionItemChunk, request)
	opts.Revision--
	opts.Before = -1
	w.fails(proto.CodeBadRequest, proto.MethodSessionHistory, opts)
	// Resubscribing without options restores the original contract.
	full = w.snapshot(sid)
	if full.ItemBase != 0 || full.Items[index].DeferredBytes != 0 || len(full.Items[index].Text) < 10000 {
		t.Fatal("incomplete legacy result")
	}
}
