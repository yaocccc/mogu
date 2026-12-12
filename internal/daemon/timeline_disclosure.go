package daemon

import (
	"encoding/json"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/view"
)

func disclosureRanges(rs []catalog.SeqRange) *view.RangeSummary {
	if len(rs) == 0 {
		return nil
	}
	s := new(view.RangeSummary)
	for j, r := range rs {
		s.Records += r.Last - r.First + 1
		if j < 3 {
			s.Ranges = append(s.Ranges, [2]uint64{r.First, r.Last})
		} else {
			s.More++
		}
	}
	return s
}

// The verification flag includes the current read's independent byte and
// position checks. The ledger alone must not attest to a replaced native item.
func timelineDisclosure(gs []catalog.Segment, i int, t catalog.Transfer, verified bool) json.RawMessage {
	if i == 0 {
		return nil
	}
	h := view.HandoffSummary{Status: "unverified"}
	if verified && t.State == "verified" && t.Source.ID == gs[i-1].ID && t.TargetSegment == gs[i].ID && t.Target == gs[i].Key && len(t.Included) > 0 {
		h.Target = "first"
		if slices.ContainsFunc(gs[:i], func(g catalog.Segment) bool { return g.Key == t.Target }) {
			h.Target = "reused"
		}
		h.Status = "complete"
		h.Included, h.Omitted = disclosureRanges(t.Included), disclosureRanges(t.Omitted)
		if h.Omitted != nil {
			h.Status = "excerpted"
		}
	}
	b, _ := json.Marshal(view.SegmentDetails{Handoff: &h})
	return b
}
