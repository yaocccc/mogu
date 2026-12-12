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
