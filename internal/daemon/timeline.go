package daemon

import (
	"context"
	"encoding/base64"
	"maps"
	"reflect"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// timelineEvidence contains no transcript. Never hold a catalog transaction
// while calling native readers. Recheck the plan before publishing its result.
type timelineEvidence struct {
	segments  []catalog.Segment
	transfers []catalog.Transfer
}

func (s *Server) timelineEvidence(ctx context.Context, id string) (timelineEvidence, error) {
	gs, e := s.index.Segments(ctx, id)
	if e != nil || len(gs) == 0 {
		return timelineEvidence{}, e
	}
	ts, e := s.index.Transfers(ctx, id)
	if e != nil {
		return timelineEvidence{}, e
	}
	last := len(gs) - 1
	if gs[last].State == "open" {
		// A candidate attached for an unaccepted transfer is not a segment.
		// Show only its source, pinned to the pre-send proof while delivery
		// is unresolved. Never read the possible target prefix as history.
		known := false
		for _, t := range ts {
			if t.Source.ID != gs[last].ID {
				continue
			}
			known = true
			if t.State == "unknown" || t.State == "attempting" {
				gs[last].Tail, gs[last].SeqEnd = t.SourceTail, t.SourceEnd
				gs[last].State = "preview"
			}
		}
		if !known && last == 0 {
			// CommitCreate may have attached the provisional target just
			// before a crash, without a send permit or a target segment.
			// Expose only the source checkpoint authenticated before release.
			if gs[0].Tail.Cursor == "" || gs[0].Tail.Fingerprint == "" {
				return timelineEvidence{}, nil
			}
			created, err := s.index.OnlyCreatedSiblings(ctx, gs[0])
			if err != nil || !created {
				return timelineEvidence{}, err
			}
			gs[0].State = "preview"
		}
	}
	return timelineEvidence{gs, ts}, nil
}

type projectedReader interface {
	ReadProjectedSpans(context.Context, driver.NativeKey, []driver.Span, session.SnapshotPreparation) ([]session.ProjectedSpan, error)
}

func projectNative(ctx context.Context, d driver.Driver, key driver.NativeKey, spans []driver.Span, prep session.SnapshotPreparation) ([]session.ProjectedSpan, error) {
	if r, ok := d.(projectedReader); ok {
		rows, err := r.ReadProjectedSpans(ctx, key, spans, prep)
		if err != nil {
			return nil, err
		}
		if len(rows) != len(spans) {
			return nil, driver.ErrHistory
		}
		for i, span := range spans {
			p := &rows[i]
			if p.Err != nil || len(p.ItemEntries) != len(p.Items) || p.History.Fingerprint == "" || span.Through != "" && p.History.Through != span.Through || span.Fingerprint != "" && p.History.Fingerprint != span.Fingerprint {
				rows[i] = session.ProjectedSpan{Err: driver.ErrHistory}
			}
		}
		return rows, nil
	}
	// A legacy single-span driver cannot prove a common version across reads.
	if _, ok := d.(driver.SpanReader); !ok && len(spans) > 1 {
		return nil, driver.ErrHistory
	}
	rows, e := driver.ReadSpans(ctx, d, key, spans)
	if e != nil {
		return nil, e
	}
	out := make([]session.ProjectedSpan, len(rows))
	for i, h := range rows {
		p := &out[i]
		p.History = h
		for _, r := range h.Records {
			p.MessageCount++
			p.Items = append(p.Items, session.Item{ID: r.ID, Role: r.Role, Text: r.Text, MessageIndex: p.MessageCount})
			p.ItemEntries = append(p.ItemEntries, r.ID)
		}
	}
	return out, nil
}

type spanBatch struct {
	spans     []driver.Span
	positions map[int]int
}
type timelineProjection struct {
	model             session.ModelInfo
	thinking          string
	activeKey         driver.NativeKey
	activeSegment     string
	activeFingerprint string
	items             []session.Item
	count             int
	prefix            *sealedProjection
}

// Actor-owned immutable display cache, not evidence for a subsequent handoff.
// A new reader/open authenticates native storage again.
type sealedProjection struct {
	scans     []catalog.ScanToken
	items     []session.Item
	count     int
	members   []catalog.Member
	segments  []catalog.Segment
	transfers []catalog.Transfer
	tails     map[driver.NativeKey]catalog.Boundary
}

func timelineID(segment, kind, id string) string {
	return segment + "/" + kind + "/" + base64.RawURLEncoding.EncodeToString([]byte(id))
}

// loadTimeline prepares immutable, bounded blocks without attaching a writer.
// Each native key is opened once, even on A -> B -> A. A corrupt native file
// cannot invalidate other keys; a Pi range failure needn't hide an intact sibling.
func (s *Server) loadTimeline(ctx context.Context, id string, ms []catalog.Member, plan timelineEvidence) (timelineProjection, error) {
	return s.loadTimelineUsing(ctx, id, ms, plan, nil)
}
func (s *Server) loadTimelineUsing(ctx context.Context, id string, ms []catalog.Member, plan timelineEvidence, cache *sealedProjection) (timelineProjection, error) {
	var out timelineProjection
	scans, err := s.index.SegmentScans(ctx, id)
	if err != nil {
		return out, err
	}
	sealed := map[driver.NativeKey]catalog.Boundary{}
	first := 0
	if cache != nil && slices.Equal(cache.scans, scans) && len(plan.segments) > 1 && slices.Equal(cache.members, ms) && slices.Equal(cache.segments, plan.segments[:len(plan.segments)-1]) && reflect.DeepEqual(cache.transfers, plan.transfers) {
		out.items = cache.items[:len(cache.items):len(cache.items)]
		out.count = cache.count
		out.prefix = cache
		first = len(cache.segments)
		maps.Copy(sealed, cache.tails)
	}
	members := map[driver.NativeKey]catalog.Member{}
	for _, m := range ms {
		members[m.Key] = m
	}
	groups := map[driver.NativeKey]*spanBatch{}
	proj := map[int]session.ProjectedSpan{}
	external := map[int]bool{}
	last := map[driver.NativeKey]int{}
	for i := first; i < len(plan.segments); i++ {
		g := plan.segments[i]
		last[g.Key] = i
		if g.State == "sealed" && (g.Tail.Cursor == "" || g.Tail.Fingerprint == "") {
			continue
		}
		b := groups[g.Key]
		if b == nil {
			b = &spanBatch{positions: map[int]int{}}
			groups[g.Key] = b
		}
		b.positions[i] = len(b.spans)
		span := driver.Span{After: g.After, Through: g.Tail.Cursor, Fingerprint: g.Tail.Fingerprint}
		if g.State == "open" {
			// Show the actual active suffix, but only on a branch containing its
			// authenticated checkpoint. Both proofs are read at the same native version.
			b.spans = append(b.spans, driver.Span{After: g.After})
			if g.Tail.Cursor != "" {
				b.spans = append(b.spans, span, driver.Span{After: g.Tail.Cursor})
			}
		} else {
			b.spans = append(b.spans, span)
		}
	}
	for k, b := range groups {
		m := members[k]
		instance, availability := s.describe([]catalog.Member{m})
		inst, ok := s.backends.Lookup(instance)
		if !ok || inst.Driver == nil || inst.Kind != k.Kind || availability != "available" {
			continue
		}
		// Only the last occurrence of a native key can have an unexplained
		// suffix. Probe on cache misses, never on live deltas.
		n := last[k]
		g := plan.segments[n]
		bounded := len(b.spans)
		probe := g.State == "sealed" && g.Tail.Cursor != ""
		if probe {
			b.spans = append(b.spans, driver.Span{After: g.Tail.Cursor})
		}
		rows, e := projectNative(ctx, inst.Driver, k, b.spans, session.TimelinePreparation())
		if probe {
			b.spans = b.spans[:bounded]
			if e == nil && len(rows) == bounded+1 {
				tail := rows[bounded]
				external[n] = tail.Err == nil && tail.History.Through != "" && tail.History.Through != g.Tail.Cursor
				rows = rows[:bounded]
			} else {
				// Failure of an optional probe cannot invalidate a fixed range.
				rows, e = projectNative(ctx, inst.Driver, k, b.spans, session.TimelinePreparation())
			}
		}
		if e != nil || len(rows) != len(b.spans) {
			continue
		}
		for idx, j := range b.positions {
			g := plan.segments[idx]
			// The active leaf and its ancestry probe must name the same leaf.
			if rows[j].Err != nil || g.State == "open" && g.Tail.Cursor != "" && (rows[j+1].Err != nil || rows[j+2].Err != nil || rows[j].History.Through != rows[j+2].History.Through) {
				continue
			}
			proj[idx] = rows[j]
		}
	}
	transfer := map[string]catalog.Transfer{}
	for _, t := range plan.transfers {
		if t.TargetSegment != "" {
			transfer[t.TargetSegment] = t
		}
	}
	for i := first; i < len(plan.segments); i++ {
		g := plan.segments[i]
		if i > 0 && i == len(plan.segments)-1 && out.prefix == nil {
			out.prefix = &sealedProjection{scans: scans, items: out.items[:len(out.items):len(out.items)], count: out.count, members: slices.Clone(ms), segments: slices.Clone(plan.segments[:i]), transfers: plan.transfers, tails: sealed}
			out.items = out.prefix.items
		}
		source := members[g.Key].Instance
		p, ok := proj[i]
		reason := "history_unavailable"
		if ok && i != 0 {
			t := transfer[g.ID]
			ok = (g.After == "" || sealed[g.Key] == t.TargetStart) && s.stripTimelineInput(g, t, &p)
			reason = "handoff_unverified"
		}
		if !ok {
			out.items = append(out.items, session.Item{ID: timelineID(g.ID, "gap", ""), Role: "history_gap", SegmentID: g.ID, Source: source, HistoryGap: reason, Text: reason, Details: timelineDisclosure(plan.segments, i, transfer[g.ID], false)})
			continue
		}
		if i == len(plan.segments)-1 && (g.State == "open" || g.State == "preview" && !slices.ContainsFunc(plan.transfers, func(t catalog.Transfer) bool { return t.State == "attempting" || t.State == "unknown" })) {
			out.activeKey, out.activeSegment = g.Key, g.ID
			out.activeFingerprint = p.History.Fingerprint
			out.model, out.thinking = p.Model, p.Thinking
		}
		for j, v := range p.Items {
			// Native tool details are opaque. Disclosure on a user/gap block
			// is daemon-authored only, never copied from native history.
			if v.Role == "user" || v.Role == "history_gap" {
				v.Details = nil
				if j == 0 && v.Role == "user" {
					v.Details = timelineDisclosure(plan.segments, i, transfer[g.ID], true)
				}
			}
			scopeTimelineItem(&v, source, g.ID)
			if v.MessageIndex > 0 {
				v.MessageIndex += out.count
			}
			out.items = append(out.items, v)
		}
		out.count += p.MessageCount
		if g.State == "sealed" {
			sealed[g.Key] = g.Tail
			if external[i] {
				const reason = "native_tail_advanced"
				out.items = append(out.items, session.Item{ID: timelineID(g.ID, "external", ""), Role: "history_gap", SegmentID: g.ID, Source: source, HistoryGap: reason, Text: reason})
			}
		}
	}
	fresh, e := s.timelineEvidence(ctx, id)
	if e != nil {
		return timelineProjection{}, e
	}
	now, e := s.index.Members(ctx, id)
	if e != nil {
		return timelineProjection{}, e
	}
	if !slices.Equal(ms, now) || !reflect.DeepEqual(fresh, plan) {
		return timelineProjection{}, logicalUnavailable("binding_changed")
	}
	return out, nil
}

// Whole-segment withholding is intentional when placement/bytes cannot be
// authenticated: a stale message ID is not enough to locate the secret prefix.
func (s *Server) stripTimelineInput(g catalog.Segment, t catalog.Transfer, p *session.ProjectedSpan) bool {
	if t.State != "verified" || t.Target != g.Key || t.TargetSegment != g.ID || t.TargetStart.Cursor != g.After || t.TargetStart.Branch != g.Tail.Branch || len(p.History.Records) == 0 || len(p.ItemEntries) != len(p.Items) {
		return false
	}
	r := p.History.Records[0]
	if !p.History.FirstUserAt(g.After, t.TargetStart.Fingerprint) || r.ID != t.MessageID {
		return false
	}
	// FirstUserAt verified the path from the segment boundary to the input.
	pos := handoff.Position{Operation: t.OperationID, Target: g.ID, Cursor: "after:" + g.After}
	m := handoff.Mapping{Position: handoff.Position{Operation: t.OperationID, Target: t.TargetSegment, Cursor: "after:" + t.TargetStart.Cursor}, MessageID: t.MessageID, PrefixBytes: t.PrefixBytes, PrefixMAC: t.PrefixMAC, InputMAC: t.InputMAC}
	clean, e := handoff.Strip(r.Text, pos, r.ID, &m, s.index.Digest)
	if e != nil {
		return false
	}
	items := make([]session.Item, 0, len(p.Items))
	found := false
	for n, v := range p.Items {
		if p.ItemEntries[n] == r.ID {
			if v.Role != "user" || found {
				return false
			}
			found = true
			v = session.Item{ID: v.ID, Role: "user", Text: clean, MessageIndex: v.MessageIndex, Images: v.Images}
		}
		items = append(items, v)
	}
	p.Items = items
	return found
}

// Install on the actor (or before publication of a new handle). The new slice
// invalidates publish's projection cache. Stream events need not reread it.
func (h *handle) installTimeline(t timelineProjection) {
	h.routeContext = nil
	h.state.Items = t.items
	h.state.MessageCount = t.count
	h.routes.prefix = t.prefix
	h.routes.displayKey, h.routes.displaySegment = t.activeKey, t.activeSegment
	if h.routes.writer == nil {
		h.state.Model, h.state.Thinking = t.model, t.thinking
		if t.activeKey.Kind == "codex" {
			h.state.Stats = session.Stats{}
			h.s.contexts.restore(&h.state.Stats, t.activeKey, t.activeFingerprint)
		}
	}
	h.replayDisplay()
	h.routes.historyGap = hasHistoryGap(t.items)
	h.routes.timelineVersion++
}

// Native history and provisional updates must use the same scoped IDs.
func scopeTimelineItem(v *session.Item, source, segment string) {
	v.Source, v.SegmentID = source, segment
	v.ID = timelineID(segment, "item", v.ID)
	if v.ToolID != "" {
		v.ToolID = timelineID(segment, "tool", v.ToolID)
	}
}

func hasHistoryGap(items []session.Item) bool {
	return slices.ContainsFunc(items, func(i session.Item) bool { return i.HistoryGap != "" && i.HistoryGap != "native_tail_advanced" })
}
