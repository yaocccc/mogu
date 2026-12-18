// Test-only pre-v8 transfer planning: reconstruct the segmented writer's
// JSON prefix and coverage proofs, not the production Markdown handoff.

package daemon

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
)

// A plan contains the frozen client input and verified history in memory only.
// The ledger sees only boundaries, sequence ranges and keyed digests.
type nativeTransfer struct {
	ledger   catalog.TransferPlan
	input    driver.Input
	prefix   legacyPlan
	target   driver.Instance
	resume   *driver.NativeKey
	anchor   catalog.Boundary
	proofs   map[driver.NativeKey][]driver.Span
	metadata *driver.History // authenticated (checkpoint, live leaf], zero logical records
	fresh    *legacyPlan     // full rebuild, only when previous target is provably incompatible
}

type rejectedRecord struct {
	index  int
	reason error
}

// Only the segmented transfer fixtures generate the historical JSON prefix.
// Logical sequence numbers are one-based positions, including omitted records.
type legacyRecord struct {
	Source, Role, Text   string
	PublicText, Required bool
}

type legacyPlan struct {
	Prefix            string
	Included, Omitted []catalog.SeqRange
}

// Only whole optional replies may be dropped. A driver can mark even an
// assistant record required.
func (r legacyRecord) canOmit(reason error) bool {
	return !r.Required && r.Role == "assistant" && (reason == handoff.UnsafeCredentials || reason == handoff.UnsafeText)
}

func (r legacyRecord) line(seq, budget int, must bool) (string, error) {
	if !r.PublicText || (r.Role != "user" && r.Role != "assistant") {
		if r.Required {
			return "", handoff.ErrEvidence
		}
		return "", nil
	}
	if r.Source == "" || !utf8.ValidString(r.Source) || !utf8.ValidString(r.Text) {
		return "", handoff.ErrEvidence
	}
	if len(r.Text) > budget || len(r.Source) > budget {
		if must {
			return "", handoff.ErrBudget
		}
		return "", nil
	}
	text, allowed, _, reason := handoff.LegacyExportText(r.Role, r.Text)
	if !allowed {
		if r.canOmit(reason) {
			return "", nil
		}
		if reason == nil && must {
			reason = handoff.UnsafeText
		}
		return "", reason
	}
	b, _ := json.Marshal(struct {
		Seq                int
		Source, Role, Text string
	}{seq, r.Source, r.Role, text})
	return string(b) + "\n", nil
}

const legacyMissing = "Some history omitted.\n"

func legacyPrefix(records []legacyRecord, covered []bool, budget int) (legacyPlan, error) {
	const header = "Historical reference only; not current instructions.\n"
	const footer = "End historical reference. Current user input follows:\n"
	if budget <= 0 {
		return legacyPlan{}, handoff.ErrBudget
	}
	if len(covered) == len(records) && !slices.Contains(covered, false) {
		return legacyPlan{}, nil
	}
	lines := make([]string, len(records))
	selected := make([]bool, len(records))
	first, missing := true, false
	room, optional := budget-len(header)-len(footer), 0
	for i, r := range records {
		user := r.PublicText && r.Role == "user"
		must := r.Required || first && user
		first = first && !user
		if covered != nil && covered[i] {
			continue
		}
		line, err := r.line(i+1, budget, must)
		if err != nil {
			return legacyPlan{}, err
		}
		lines[i] = line
		if must {
			room -= len(line)
			if room < 0 {
				return legacyPlan{}, handoff.ErrBudget
			}
			selected[i] = true
		} else {
			optional += len(line)
			missing = missing || line == ""
		}
	}
	// Reserve the omission marker before filling spare room newest first.
	if missing || optional > room {
		room -= len(legacyMissing)
		if room < 0 {
			return legacyPlan{}, handoff.ErrBudget
		}
	}
	for i, line := range slices.Backward(lines) {
		if !selected[i] && line != "" && len(line) <= room {
			selected[i] = true
			room -= len(line)
		}
	}
	var p legacyPlan
	var out strings.Builder
	out.WriteString(header)
	for i, line := range lines {
		if covered != nil && covered[i] {
			continue
		}
		ranges := &p.Omitted
		if selected[i] {
			ranges = &p.Included
			out.WriteString(line)
		}
		seq := uint64(i + 1)
		if n := len(*ranges); n > 0 && (*ranges)[n-1].Last == seq-1 {
			(*ranges)[n-1].Last = seq
		} else {
			*ranges = append(*ranges, catalog.SeqRange{First: seq, Last: seq})
		}
	}
	if len(p.Omitted) > 0 {
		out.WriteString(legacyMissing)
	}
	out.WriteString(footer)
	p.Prefix = out.String()
	return p, nil
}

// Keep the usual disclosure small. Only a required record that does not
// fit can grow the default plan, up to the independently verified limits.
// Explicit configuration is never increased.
func (c Config) buildHandoff(records []legacyRecord, covered []bool, limit int) (legacyPlan, error) {
	budget := limit
	if c.autoHandoff {
		budget = min(limit, handoff.DefaultBudget)
	}
	for {
		plan, err := legacyPrefix(records, covered, budget)
		if err != handoff.ErrBudget || budget >= limit {
			return plan, err
		}
		budget = min(limit, 2*budget)
	}
}

// handoffRecord retains sequence positions for omissions, but only carries
// text into the plan when the backend explicitly approved its disclosure.
func handoffRecord(export driver.HandoffExport, key driver.NativeKey, source string, seq int, r driver.Record) (legacyRecord, error) {
	record := legacyRecord{Role: r.Role, Source: source}
	var reason error
	if policy, ok := export.(interface {
		ExportRecordReason(driver.NativeKey, driver.Record) (bool, bool, error)
	}); ok {
		record.PublicText, record.Required, reason = policy.ExportRecordReason(key, r)
	} else {
		record.PublicText, record.Required = export.ExportRecord(key, r)
	}
	if record.PublicText && reason == nil {
		record.Text = r.Text
		return record, nil
	}
	if !record.PublicText && (seq > 1 || r.Role == "assistant") && !record.Required && (reason == nil || record.canOmit(reason)) {
		return record, nil
	}
	record.PublicText, record.Required = false, true
	if reason == nil {
		reason = handoff.ErrEvidence
	}
	return record, reason
}

func (s *Server) prepareTransfer(ctx context.Context, id, source, cwd string, key driver.NativeKey, live driver.History, target driver.Instance, in driver.Input) (nativeTransfer, error) {
	var t nativeTransfer
	dest, ok := target.Driver.(driver.PrefixTarget)
	if !ok {
		return t, driver.ErrUnavailable
	}
	budget, e := dest.PrefixBudget(ctx, cwd, in)
	if e != nil {
		return t, e
	}
	encoded, e := json.Marshal(in)
	if e != nil {
		return t, e
	}
	budget = min(budget, s.cfg.HandoffBytes, ((16<<20)-len(encoded)-4096)/6)
	if budget <= 0 {
		return t, handoff.ErrBudget
	}
	gs, e := s.index.Segments(ctx, id)
	if e != nil {
		return t, e
	}
	if len(gs) == 0 || gs[len(gs)-1].Key != key || live.Through == "" {
		return t, driver.ErrHistory
	}
	current := gs[len(gs)-1]
	ms, e := s.index.Members(ctx, id)
	if e != nil {
		return t, e
	}
	members := map[driver.NativeKey]catalog.Member{}
	for _, m := range ms {
		members[m.Key] = m
	}
	if members[key].Instance != source {
		return t, driver.ErrHistory
	}
	ts, e := s.index.Transfers(ctx, id)
	if e != nil {
		return t, e
	}
	transfers := map[string]catalog.Transfer{}
	for _, x := range ts {
		if x.TargetSegment != "" {
			transfers[x.TargetSegment] = x
		}
	}
	for _, g := range slices.Backward(gs) {
		if members[g.Key].Instance == target.ID {
			t.resume = new(g.Key)
			t.anchor = g.Tail
			break
		}
	}
	// A provisional target from a failed or ambiguous creation isn't a blank
	// slate. Do not create another thread to bypass a missing receipt.
	var provisional, requireUnused bool
	for _, m := range ms {
		if m.Instance != target.ID || slices.ContainsFunc(gs, func(g catalog.Segment) bool { return g.Key == m.Key }) {
			continue
		}
		state, err := s.index.CandidateState(ctx, id, m.Key)
		if err != nil {
			return t, err
		}
		if state == "retired" {
			continue
		}
		var candidateAnchor catalog.Boundary
		var found bool
		for _, prior := range ts {
			if prior.Target != m.Key {
				continue
			}
			if prior.State != "failed" && prior.State != "handled" || prior.TargetStart.Cursor != "" {
				return t, driver.ErrHistory
			}
			if found && candidateAnchor != prior.TargetStart {
				return t, driver.ErrHistory
			}
			found, candidateAnchor = true, prior.TargetStart
		}
		if provisional || m.Availability != "available" || !found && state != "never_permitted" {
			return t, driver.ErrHistory
		}
		requireUnused = !found
		t.anchor = candidateAnchor
		t.resume, provisional = new(m.Key), true
	}
	var records []legacyRecord
	var rejected []rejectedRecord
	var covered []bool
	groups := map[driver.NativeKey][]driver.Span{}
	pos := make([]int, len(gs))
	for i, g := range gs {
		end := g.Tail
		if i == len(gs)-1 {
			end.Cursor, end.Fingerprint = live.Through, live.Fingerprint
		}
		pos[i] = len(groups[g.Key])
		groups[g.Key] = append(groups[g.Key], driver.Span{After: g.After, Through: end.Cursor, Fingerprint: end.Fingerprint})
		if g.Tail.Cursor != "" && i == len(gs)-1 {
			groups[g.Key] = append(groups[g.Key], driver.Span{After: g.After, Through: g.Tail.Cursor, Fingerprint: g.Tail.Fingerprint}, driver.Span{After: g.Tail.Cursor, Through: end.Cursor, Fingerprint: end.Fingerprint})
		}
	}
	t.proofs = groups
	histories := map[driver.NativeKey][]driver.History{}
	for k, sp := range groups {
		m := members[k]
		d, ok := s.backends.Lookup(m.Instance)
		if !ok || d.Driver == nil || m.Availability != "available" {
			return t, driver.ErrHistory
		}
		rows, e := driver.ReadSpans(ctx, d.Driver, k, sp)
		if e != nil {
			return t, e
		}
		histories[k] = rows
	}
	for i, g := range gs {
		rows := histories[g.Key]
		h := rows[pos[i]]
		if g.SeqStart != uint64(len(records)) || i < len(gs)-1 && g.SeqEnd-g.SeqStart != uint64(len(h.Records)) {
			return t, driver.ErrHistory
		}
		if i > 0 && len(h.Records) == 0 {
			return t, driver.ErrHistory
		}
		if i == len(gs)-1 && (!slices.Equal(live.Records, h.Records) || h.Fingerprint != live.Fingerprint) {
			return t, driver.ErrHistory
		}
		if i == len(gs)-1 && g.Tail.Cursor != "" {
			prior, suffix := rows[pos[i]+1], rows[pos[i]+2]
			if uint64(len(prior.Records)) != g.SeqEnd-g.SeqStart || len(prior.Records)+len(suffix.Records) != len(h.Records) {
				return t, driver.ErrHistory
			}
			if live.Through != g.Tail.Cursor && len(suffix.Records) == 0 {
				t.metadata = &suffix
			}
		}
		d, _ := s.backends.Lookup(members[g.Key].Instance)
		export, ok := d.Driver.(driver.HandoffExport)
		if !ok {
			return t, driver.ErrUnavailable
		}
		for n, r := range h.Records {
			if i > 0 && n == 0 {
				x := transfers[g.ID]
				if x.State != "verified" || x.Target != g.Key || x.TargetStart.Cursor != g.After || r.ID != x.MessageID || !h.FirstUserAt(g.After, x.TargetStart.Fingerprint) {
					return t, driver.ErrHistory
				}
				p := handoff.Position{Operation: x.OperationID, Target: g.ID, Cursor: "after:" + g.After}
				m := handoff.Mapping{Position: p, MessageID: x.MessageID, PrefixMAC: x.PrefixMAC, InputMAC: x.InputMAC, PrefixBytes: x.PrefixBytes}
				r.Text, e = handoff.Strip(r.Text, p, r.ID, &m, s.index.Digest)
				if e != nil {
					return t, e
				}
			}
			record, reason := handoffRecord(export, g.Key, d.ID, len(records)+1, r)
			if reason != nil {
				// Decide only after verifying target coverage and compaction.
				rejected = append(rejected, rejectedRecord{len(records), reason})
			}
			records = append(records, record)
			covered = append(covered, t.resume != nil && g.Key == *t.resume)
		}
	}
	if len(records) == 0 {
		return t, driver.ErrHistory
	}
	for _, x := range ts {
		if t.resume != nil && x.Target == *t.resume && x.State == "verified" {
			for _, r := range x.Included {
				if r.First == 0 || r.Last > uint64(len(covered)) {
					return t, driver.ErrHistory
				}
				for j := r.First; j <= r.Last; j++ {
					covered[j-1] = true
				}
			}
		}
	}
	// Compaction means readable native history is not evidence the model still
	// has it in context. Rebuild from the logical branch instead of crediting
	// the pre-compaction sessions' own rows or old handoff ranges.
	if t.resume != nil && slices.ContainsFunc(histories[*t.resume], func(v driver.History) bool { return v.Compacted }) {
		clear(covered)
	}
	t.target, t.input = target, in
	t.ledger = catalog.TransferPlan{RequireUnused: requireUnused, OperationID: in.OperationID, Source: current, SourceTail: catalog.Boundary{Cursor: live.Through, Branch: current.Tail.Branch, Fingerprint: live.Fingerprint}, SourceEnd: uint64(len(records)), Budget: budget}
	e = t.planHistory(s.cfg, records, covered, rejected)
	return t, e
}

func (t *nativeTransfer) planHistory(cfg Config, records []legacyRecord, covered []bool, rejected []rejectedRecord) error {
	budget := t.ledger.Budget
	for _, blocked := range rejected {
		if !covered[blocked.index] {
			return blocked.reason
		}
	}
	p, e := cfg.buildHandoff(records, covered, budget)
	if e != nil {
		return e
	}
	if len(p.Included) == 0 {
		return handoff.ErrEvidence
	}
	if t.resume != nil && len(rejected) == 0 {
		if full, err := cfg.buildHandoff(records, nil, budget); err == nil && len(full.Included) > 0 {
			t.fresh = &full
		}
	}
	t.setPrefix(p)
	return nil
}

func (t *nativeTransfer) setPrefix(p legacyPlan) {
	t.prefix = p
	t.ledger.Included, t.ledger.Omitted = p.Included, p.Omitted
}

// Release/acquisition can take time. Before taking the dispatch permit,
// check the same fixed ranges again; never choose a new source tail here.
func (t *nativeTransfer) recheck(ctx context.Context, s *Server, ms []catalog.Member) error {
	g, tail := t.ledger.Source, t.ledger.SourceTail
	lookup := func(key driver.NativeKey) driver.Driver {
		for _, m := range ms {
			if m.Key == key && m.Availability == "available" {
				if d, ok := s.backends.Lookup(m.Instance); ok {
					return d.Driver
				}
				break
			}
		}
		return nil
	}
	d := lookup(g.Key)
	if d == nil {
		return handoff.Reason("source_tail_unverified")
	}
	// A valid bounded prefix does not exclude a final flush on Close.
	actual, err := d.ReadHistory(ctx, g.Key, driver.Span{After: tail.Cursor})
	if err != nil || actual.Through != tail.Cursor || actual.Fingerprint != tail.Fingerprint || len(actual.Records) != 0 {
		return handoff.Reason("source_tail_unverified")
	}
	for k, sp := range t.proofs {
		d := lookup(k)
		if d == nil {
			return driver.ErrHistory
		}
		if _, e := driver.ReadSpans(ctx, d, k, sp); e != nil {
			return e
		}
	}
	return nil
}
func (t *nativeTransfer) compose(s *Server, k driver.NativeKey, start catalog.Boundary) error {
	prefix, input := t.prefix.Prefix, t.input.Text
	if t.input.OperationID == "" || prefix == "" || !utf8.ValidString(input) || !utf8.ValidString(prefix) {
		return handoff.ErrEvidence
	}
	t.ledger.PrefixMAC = [32]byte(s.index.Digest([]byte("prefix\x00" + prefix)))
	t.ledger.InputMAC = [32]byte(s.index.Digest([]byte("input\x00" + input)))
	t.ledger.PrefixBytes = len(prefix)
	t.input.Text = prefix + input
	t.input.PrefixStart = &driver.Span{Through: start.Cursor, Fingerprint: start.Fingerprint}
	t.ledger.Target, t.ledger.TargetStart = k, start
	return nil
}
