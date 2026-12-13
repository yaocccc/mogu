package daemon

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func TestMultiBackendTimelineBudget(t *testing.T) {
	h := handle{id: "reader", logicalOnly: true, timelineMembers: []catalog.Member{{Instance: "fixture"}}, subs: map[*peer]*transcriptWindow{}}
	// Escaped JSON, not just raw text, has to fit in the frame.
	item := view.Item{ID: "block", SegmentID: "segment", Source: "fixture", Role: "assistant", Text: strings.Repeat("<", (8<<20)/6+1)}
	h.snapshot = proto.Snapshot{Revision: 2, Items: []view.Item{item}}
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 1)}
	h.request(p, testSessionCall(t, proto.Frame{ID: 1, Method: proto.MethodSessionSubscribe, Params: marshal(proto.SessionRef{Session: h.id})}))
	var reply proto.Frame
	if e := json.Unmarshal((<-p.out).data, &reply); e != nil || reply.Error == nil || reply.Error.Reason != "history_too_large" {
		t.Fatal(e, reply.Error)
	}
	if len(h.subs) != 0 {
		t.Fatal("failed subscription installed")
	}
	w := &peer{ctx: t.Context(), out: make(chan outgoing, 1)}
	h.subs[p] = nil
	h.subs[w] = &transcriptWindow{budget: minHistoryBytes}
	h.emitPatch(proto.Patch{Session: h.id, Revision: 2, Items: &proto.ItemsPatch{Items: h.snapshot.Items}})
	for peer, want := range map[*peer]string{p: proto.EventSessionClosed, w: proto.EventSessionPatch} {
		var f proto.Frame
		data := (<-peer.out).data
		if e := json.Unmarshal(data, &f); e != nil || f.Event != want || len(data) > 1024 || bytes.Contains(data, []byte("\\u003c")) {
			t.Fatal(e, f.Event, len(data))
		}
	}
	page := h.historyPage(1, minHistoryBytes, false)
	if len(page.Items) != 1 || page.Items[0].DeferredBytes == 0 || page.Items[0].SegmentID != "segment" || page.Items[0].Source != "fixture" {
		t.Fatal("lost scoped marker")
	}
}
