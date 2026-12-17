package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func BenchmarkPublishTailDelta(b *testing.B) {
	for _, n := range []int{100, 10000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			h := newHandle(&Server{}, "", "/fixture")
			messages := make([]string, n)
			for i := range messages {
				messages[i] = fmt.Sprintf(`{"role":"user","content":"history %d"}`, i)
			}
			require.NoError(b, h.state.LoadMessages([]byte(`{"messages":[`+strings.Join(messages, ",")+`]}`)))
			delta := []rpc.Event{{Data: []byte(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"x"}}`)}}
			h.apply(delta)
			b.ReportAllocs()
			for b.Loop() {
				h.apply(delta)
			}
			require.That(b, len(h.snapshot.Items[n].Text) == b.N+1, "lost output")
		})
	}
}

func TestDiffItemsChecksPrefixIdentity(t *testing.T) {
	old := []session.Item{{ID: "a", Text: "old"}, {ID: "b", Text: "b"}}
	next := []session.Item{{ID: "a", Text: "new"}, {ID: "b", Text: "b+"}}
	var p proto.Patch
	diffItems(&p, old, next, next[:1])
	require.That(t, p.Items != nil && p.Items.Start == 0, "skipped unpublished changes")
	old[0] = next[0]
	p = proto.Patch{}
	diffItems(&p, old, next, old[:1])
	require.That(t, p.Items == nil && len(p.Deltas) == 1 && p.Deltas[0].Index == 1 && p.Deltas[0].Text == "+")
}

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
		patch := receiveWindowPatch(t, p)
		require.Thatf(t, !(step == 1 && (patch.Items == nil || patch.Items.Start != 1 || len(patch.Deltas) != 1 || patch.Deltas[0].Text != "A")), "mixed text/tail not incremental: %+v", patch)
		require.NoError(t, receiver.Apply(patch))
		want, _ := json.Marshal(h.snapshot)
		got, _ := json.Marshal(receiver)
		require.Thatf(t, string(got) == string(want), "step %d reconstruction mismatch", step)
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
	require.That(t, slow.ctx.Err() != nil && live.ctx.Err() == nil && len(live.out) == 2, "backpressure was dropped or applied globally")
}

func TestPiTailAppendKeepsCapturedSnapshotsAndPatchHistory(t *testing.T) {
	h := newHandle(&Server{}, "", "/fixture")
	require.NoError(t, h.state.LoadMessages([]byte(`{"messages":[{"role":"user","content":"question"},{"role":"custom","customType":"web-search-content-ready","content":"hidden"}]}`)))
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 2)}
	h.subs[p] = nil
	var client proto.Snapshot
	update := func(events ...rpc.Event) {
		t.Helper()
		h.apply(events)
		require.That(t, len(p.out) == 1, "expected one patch for a changed transcript")
		require.NoError(t, client.Apply(receiveWindowPatch(t, p)))
		want, _ := json.Marshal(h.snapshot)
		got, _ := json.Marshal(client)
		require.That(t, bytes.Equal(got, want), "patch no longer reconstructs the published snapshot")
	}
	think := rpc.Event{Data: []byte(`{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","contentIndex":0,"delta":"想"}}`)}
	text := rpc.Event{Data: []byte(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":1,"delta":"答"}}`)}
	update(think)
	base := &h.snapshot.Items[0]
	update(think, think)
	require.That(t, &h.snapshot.Items[0] == base, "copied private history for a tail append")
	held := h.captureSnapshot()
	page := h.historyPage(len(held.Items), defaultHistoryBytes, &transcriptWindow{})
	h.publish() // An unchanged publication must not release the captured slice.
	update(think)
	update(text)
	update(text, text)
	saved := h.captureSnapshot()
	before, _ := json.Marshal(saved)
	read := make(chan bool, 1)
	go func() {
		for range 50 {
			got, err := json.Marshal(saved)
			if err != nil || !bytes.Equal(got, before) {
				read <- false
				return
			}
		}
		read <- true
	}()
	for range 20 {
		update(text)
	}
	require.That(t, <-read && saved.Items[2].Text == "答答答", "retained text snapshot changed")
	require.That(t, held.Items[1].Thinking == "想想想" && page.Items[1].Thinking == "想想想", "retained thinking changed")
	require.That(t, client.Items[1].Thinking == "想想想想" && client.Items[2].Text == strings.Repeat("答", 23))
	require.That(t, h.itemSize(1) == len(marshal(client.Items[1])), "incorrect cached item size")
	// A native correction wins, including when a delta follows it in the same batch.
	update(rpc.Event{Data: []byte(`{"type":"message_update","message":{"role":"assistant","content":[{"type":"thinking","thinking":"new"},{"type":"text","text":"corrected"}]}}`)}, text)
	update(text)
	require.That(t, client.Items[2].Text == "corrected答答" && saved.Items[2].Text == "答答答")
}
