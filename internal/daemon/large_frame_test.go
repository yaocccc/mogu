package daemon

import (
	"encoding/json"
	"testing"

	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

func TestLargeFrameDisplayKeepsHistoryAndLiveEvents(t *testing.T) {
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 10)}
	h := &handle{s: &Server{fast: &fastMode{}}, id: "handle", file: "f", phase: proto.PhaseLive, subs: map[*peer]*transcriptWindow{p: nil}}
	h.state.ID, h.state.File = "s", "f"
	if err := h.state.LoadEntries([]byte(`{"entries":[{"type":"message","id":"a","message":{"role":"user","content":"previous"}}]}`)); err != nil {
		t.Fatal(err)
	}
	h.state.Apply([]byte(`{"type":"agent_start"}`))
	h.resetLive()
	meta, err := session.SnapshotPreparation{}.Prepare([]byte(`{"sessionId":"s","sessionFile":"f","model":{"id":"new"}}`), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.observePiHistoryLimit(meta)
	h.observePiHistoryLimit(meta)
	h.applyStartSnapshot(session.State{}, "s", meta)
	if !h.skipEntries || len(p.out) != 1 || h.state.Busy || len(h.state.Items) != 1 || h.state.Items[0].Text != "previous" || h.state.Model.ID != "new" {
		t.Fatal("expected one warning, retained history, new model and no stale run")
	}
	h.apply([]rpc.Event{
		{Err: rpc.ErrFrameTooLarge},
		{Data: []byte(`{"type":"message_end","message":{"role":"assistant","content":"later"}}`)},
	})
	h.state.ApplySnapshot(meta)
	if h.rev != 2 || h.phase != proto.PhaseLive || len(h.state.Items) != 2 || h.state.Items[1].Text != "later" {
		t.Fatalf("lost live update: rev=%d phase=%s items=%+v", h.rev, h.phase, h.state.Items)
	}
	warnings := 0
	for len(p.out) > 0 {
		var frame proto.Frame
		if err := json.Unmarshal((<-p.out).data, &frame); err != nil {
			t.Fatal(err)
		}
		if frame.Event == proto.EventSessionNotify {
			warnings++
		}
	}
	if warnings != 2 {
		t.Fatalf("got %d notifications, want one per degradation and skipped event", warnings)
	}
	h.resetLive()
	if h.skipEntries {
		t.Fatal("replacement writer must retry get_entries")
	}
	h.state.ID = "different"
	h.applyStartSnapshot(session.State{}, "s", meta)
	if len(h.state.Items) != 0 {
		t.Fatal("history reused across native session identities")
	}
}
