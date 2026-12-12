package daemon

import (
	"context"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
)

// Check the current live branch against its durable prefix, not the most
// recently appended record on disk. This reads only the active native key.
func (s *Server) currentProgress(ctx context.Context, id string, w *execution.Session) (catalog.Segment, catalog.Boundary, uint64, error) {
	var g catalog.Segment
	var b catalog.Boundary
	m, e := s.index.CurrentMember(ctx, id)
	if e != nil || m.Availability != "available" || m.Key != w.Source().Key {
		return g, b, 0, driver.ErrHistory
	}
	d, ok := s.backends.Lookup(m.Instance)
	if !ok {
		return g, b, 0, driver.ErrUnavailable
	}
	gs, e := s.index.Segments(ctx, id)
	if e != nil || len(gs) == 0 {
		return g, b, 0, driver.ErrHistory
	}
	g = gs[len(gs)-1]
	if g.State != "open" || g.Key != m.Key {
		return g, b, 0, driver.ErrHistory
	}
	h, e := w.ReadLiveHistory(ctx, g.After)
	if e != nil || h.Through == "" || h.Fingerprint == "" {
		return g, b, 0, driver.ErrHistory
	}
	if g.Tail.Cursor != "" {
		rows, e := driver.ReadSpans(ctx, d.Driver, m.Key, []driver.Span{{After: g.After, Through: g.Tail.Cursor, Fingerprint: g.Tail.Fingerprint}, {After: g.Tail.Cursor, Through: h.Through, Fingerprint: h.Fingerprint}})
		if e != nil || uint64(len(rows[0].Records)) != g.SeqEnd-g.SeqStart {
			return g, b, 0, driver.ErrHistory
		}
	}
	b = catalog.Boundary{Cursor: h.Through, Branch: g.Tail.Branch, Fingerprint: h.Fingerprint}
	return g, b, g.SeqStart + uint64(len(h.Records)), nil
}

// Attempt read-only reconciliation. The prior position must come from the
// target reader (including the explicit root), not a cursor copied from the
// ledger. Neither a match on text nor an operation ID is a native receipt.
func (s *Server) verifyPrefix(ctx context.Context, d driver.PrefixTarget, p catalog.TransferPlan, receipt string, r driver.Receipt) bool {
	if r.MessageID == "" {
		return false
	}
	var before driver.History
	var row driver.Record
	e := driver.AwaitReadback(ctx, func() error {
		var err error
		before, row, err = d.ReadAcceptedInput(ctx, p.Target, r)
		return err
	})
	if e != nil || row.ID != r.MessageID || row.Role != "user" || row.Parent != before.Through || p.PrefixBytes <= 0 || p.PrefixBytes > len(row.Text) {
		return false
	}
	start := p.TargetStart
	if before.Through != start.Cursor && start.Cursor != "" && p.Target.Kind == "pi" {
		// ReadAcceptedInput authenticates the full parent branch. On reuse,
		// isolate the settings after the sealed cursor at that same version.
		reader, ok := d.(driver.HistoryReader)
		if !ok || before.Through == "" || before.Fingerprint == "" {
			return false
		}
		span := driver.Span{After: start.Cursor, Through: before.Through, Fingerprint: before.Fingerprint}
		before, e = reader.ReadHistory(ctx, p.Target, span)
		if e != nil || before.Through != span.Through || before.Fingerprint != span.Fingerprint {
			return false
		}
	}
	if !before.AtStart(start.Cursor, start.Fingerprint) {
		return false
	}
	var pre, in [32]byte
	copy(pre[:], s.index.Digest([]byte("prefix\x00"+row.Text[:p.PrefixBytes])))
	copy(in[:], s.index.Digest([]byte("input\x00"+row.Text[p.PrefixBytes:])))
	return s.index.VerifyTransfer(ctx, p.OperationID, catalog.Verification{Target: p.Target, Start: start, Receipt: receipt, MessageID: row.ID, PrefixBytes: p.PrefixBytes, PrefixMAC: pre, InputMAC: in}) == nil
}

// Reopen can encounter an authenticated acceptance whose native item had not
// been flushed yet. Run on the logical-open path, outside the actor. Only
// correlate stored native acceptance; never promote unknown or issue a write.
func (s *Server) reconcilePrefixes(ctx context.Context, id string, ms []catalog.Member) {
	ts, e := s.index.Transfers(ctx, id)
	if e != nil {
		return
	}
	for _, t := range ts {
		if t.State != "accepted" || t.Receipt == "" {
			continue
		}
		for _, m := range ms {
			if m.Key != t.Target || m.Availability != "available" {
				continue
			}
			instance, availability := s.describe([]catalog.Member{m})
			inst, ok := s.backends.Lookup(instance)
			if !ok || availability != "available" {
				continue
			}
			d, ok := inst.Driver.(driver.PrefixTarget)
			if !ok {
				continue
			}
			if m.Key.Kind == "pi" {
				// An ACK alone cannot discover a Pi user item. Use only the
				// exact message already correlated with this native receipt.
				if t.MessageID != "" {
					s.verifyPrefix(ctx, d, t.TransferPlan, t.Receipt, driver.Receipt{State: driver.Accepted, AckID: t.Receipt, MessageID: t.MessageID})
				}
				continue
			}
			recoverable, ok := inst.Driver.(driver.RecoverablePrefixTarget)
			if !ok {
				continue
			}
			r, e := recoverable.RecoverReceipt(ctx, m.Key, t.Receipt, t.MessageID)
			if e != nil || r.State != driver.Accepted || r.MessageID == "" || (t.MessageID != "" && r.MessageID != t.MessageID) || r.AckID != t.Receipt && r.TurnID != t.Receipt {
				continue
			}
			s.verifyPrefix(ctx, d, t.TransferPlan, t.Receipt, r)
		}
	}
}
