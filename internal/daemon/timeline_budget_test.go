package daemon

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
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
	err := json.Unmarshal((<-p.out).data, &reply)
	require.That(t, err == nil && reply.Error != nil && reply.Error.Reason == "history_too_large", err, reply.Error)
	require.That(t, len(h.subs) == 0, "failed subscription installed")
	w := &peer{ctx: t.Context(), out: make(chan outgoing, 1)}
	h.subs[p] = nil
	h.subs[w] = &transcriptWindow{budget: minHistoryBytes}
	h.emitPatch(proto.Patch{Session: h.id, Revision: 2, Items: &proto.ItemsPatch{Items: h.snapshot.Items}})
	for peer, want := range map[*peer]string{p: proto.EventSessionClosed, w: proto.EventSessionPatch} {
		var f proto.Frame
		data := (<-peer.out).data
		err := json.Unmarshal(data, &f)
		require.That(t, err == nil && f.Event == want && len(data) <= 1024 && !bytes.Contains(data, []byte("\\u003c")), err, f.Event, len(data))
	}
	page := h.historyPage(1, minHistoryBytes, &transcriptWindow{})
	require.That(t, len(page.Items) == 1 && page.Items[0].DeferredBytes != 0 && page.Items[0].SegmentID == "segment" &&
		page.Items[0].Source == "fixture", "lost scoped marker")
}

func TestHandoffDisclosureIsBoundedAndReverified(t *testing.T) {
	a := driver.NativeKey{ID: "private-native-A"}
	b := driver.NativeKey{ID: "private-native-B"}
	gs := []catalog.Segment{{ID: "one", Key: a}, {ID: "two", Key: b}, {ID: "three", Key: a}}
	x := catalog.Transfer{TransferPlan: catalog.TransferPlan{Source: gs[1], Target: a, OperationID: "private-operation", Included: []catalog.SeqRange{{First: 1, Last: 4}, {First: 7, Last: 7}, {First: 9, Last: 12}, {First: 14, Last: 15}}, Omitted: []catalog.SeqRange{{First: 5, Last: 6}}}, TargetSegment: "three", State: "verified", Receipt: "private-receipt", MessageID: "private-item"}
	require.That(t, timelineDisclosure(gs, 0, x, true) == nil, "first segment claimed a handoff")
	bts := timelineDisclosure(gs, 2, x, true)
	var details view.SegmentDetails
	require.NoError(t, json.Unmarshal(bts, &details))
	h := details.Handoff
	require.Thatf(t, h != nil && h.Status == "excerpted" && h.Target == "reused" && h.Included.Records == 11 && h.Included.More == 1 && len(h.Included.Ranges) == 3 && h.Omitted.Records == 2 && !(strings.Contains(string(bts), "private")), "unexpected summary %s", bts)
	x.Source, x.Target, x.TargetSegment, x.Omitted = gs[0], b, "two", nil
	if s := string(timelineDisclosure(gs, 1, x, true)); !strings.Contains(s, `"target":"first"`) || !strings.Contains(s, `"status":"complete"`) || strings.Contains(s, "omitted") {
		t.Fatal(s)
	}
	for _, data := range []json.RawMessage{timelineDisclosure(gs, 1, x, false), timelineDisclosure(gs, 2, x, true)} {
		require.Thatf(t, string(data) == `{"handoff":{"status":"unverified"}}`, "unverified placement disclosed metadata: %s", data)
	}
	x.State = "accepted"
	if s := string(timelineDisclosure(gs, 1, x, true)); s != `{"handoff":{"status":"unverified"}}` {
		t.Fatal(s)
	}
}
