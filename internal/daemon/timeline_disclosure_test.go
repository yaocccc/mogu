package daemon

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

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
	if h == nil || h.Status != "excerpted" || h.Target != "reused" || h.Included.Records != 11 || h.Included.More != 1 || len(h.Included.Ranges) != 3 || h.Omitted.Records != 2 || strings.Contains(string(bts), "private") {
		t.Fatalf("unexpected summary %s", bts)
	}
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
