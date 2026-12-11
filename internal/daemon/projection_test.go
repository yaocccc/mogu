package daemon

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

func TestMixedDeltaTailAndTruncation(t *testing.T) {
	s := &Server{}
	h := newHandle(s, "", "/fixture")
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 8)}
	h.subs[p] = nil // full subscription
	var receiver proto.Snapshot
	for step, items := range [][]session.Item{
		{{ID: "a", Text: "A"}, {ID: "b", Text: "B"}, {ID: "c", Text: "C"}},
		{{ID: "a", Text: "AA"}, {ID: "b", Text: "B", Running: true}, {ID: "d", Thinking: "new"}},
		{{ID: "a", Text: "AA", Thinking: "think"}},
		{},
	} {
		h.state.Items = items
		h.publish()
		msg := <-p.out
		var f proto.Frame
		var patch proto.Patch
		if err := json.Unmarshal(msg.data, &f); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(f.Data, &patch); err != nil {
			t.Fatal(err)
		}
		if step == 1 && (patch.Items == nil || patch.Items.Start != 1 || len(patch.Deltas) != 1 || patch.Deltas[0].Text != "A") {
			t.Fatalf("mixed text/tail not incremental: %+v", patch)
		}
		if err := receiver.Apply(patch); err != nil {
			t.Fatal(err)
		}
		want, _ := json.Marshal(h.snapshot)
		got, _ := json.Marshal(receiver)
		if string(got) != string(want) {
			t.Fatalf("step %d reconstruction mismatch", step)
		}
	}
}
func TestBackpressureDisconnectsOnlySlowReader(t *testing.T) {
	newPeer := func(n int) *peer {
		ctx, cancel := context.WithCancel(t.Context())
		return &peer{ctx: ctx, cancel: cancel, out: make(chan outgoing, n)}
	}
	slow, live := newPeer(1), newPeer(2)
	s := Server{peers: map[*peer]bool{slow: true, live: true}}
	for _, name := range []string{"first", "second"} {
		s.broadcastLocked(event(name, struct{}{}))
	}
	if slow.ctx.Err() == nil || live.ctx.Err() != nil || len(live.out) != 2 {
		t.Fatal("backpressure was dropped or applied globally")
	}
}
