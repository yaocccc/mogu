package daemon

import (
	"context"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
)

// Only the authenticated, persisted branch selected by this writer can
// publish a live draft. An unavailable cursor is not an empty history and
// cannot authorize a different leaf. Always query the writer off the actor.
func liveDraft(ctx context.Context, store driver.DraftStore, w *execution.Session, cwd string) (driver.Metadata, driver.Span, bool, error) {
	key := w.Source().Key
	history, err := w.ReadLiveHistory(ctx, "")
	if err != nil || history.Through == "" {
		m, _, err := store.InspectDraft(ctx, key, cwd)
		return m, driver.Span{}, false, err
	}
	m, ready, err := store.InspectDraftLeaf(ctx, key, cwd, history.Through)
	return m, driver.Span{Through: history.Through, Fingerprint: history.Fingerprint}, ready, err
}

// A native append can precede either the input receipt or a live event.
// Events expedite the check; the draft timer covers a silent append. The
// operation ledger is never advanced from a history observation.
func (h *handle) probeDraft() {
	c, w := h.creation, h.routes.writer
	if c == nil || c.probing || c.store == nil || w == nil || w.Source().Key != c.key || h.routes.writeFenced() {
		return
	}
	c.probing = true
	store, key, cwd := c.store, c.key, c.cwd
	h.goWithTimeout(h.s.ctx, 5*time.Second, func(ctx context.Context) {
		m, _, ready, err := liveDraft(ctx, store, w, cwd)
		h.post(func() {
			if h.creation == nil || h.creation.key != key || h.routes.writer != w {
				return
			}
			h.creation.probing = false
			if err == nil && ready && !h.routes.writeFenced() && h.publishCreation(h.s.ctx, m) == nil {
				// Replay only the latest stable cursor; a new run invalidates it.
				if backend.ProjectionFor(key.Kind).RecordedContext && w.Source().Key == key {
					h.readRouteThrough(h.routes.history.takeNext())
				}
				h.publish()
			}
		})
	})
}

// A stopped writer can have an accepted prompt without a saved message.
// A verified header and idle proof let us restore the exact owner so the
// existing receipt reconciliation can run. This does not infer delivery.
func (s *Server) bindDraftTail(ctx context.Context, op, instance string, m driver.Metadata) (catalog.Logical, error) {
	i, ok := s.backends.Lookup(instance)
	reader, canProve := i.Driver.(interface {
		driver.IdleProver
		driver.DraftStore
	})
	if !ok || !canProve || s.blockedRouteWriter(instance, m.Key) {
		return catalog.Logical{}, catalog.ErrUnresolved
	}
	proof, err := reader.AcquireIdle(ctx, m.Key)
	if err != nil || proof == nil {
		return catalog.Logical{}, catalog.ErrUnresolved
	}
	defer proof.Close()
	verified, ready, err := reader.InspectDraft(ctx, m.Key, m.CWD)
	branch, ok := proof.(branchProof)
	if err != nil || verified.Key != m.Key || ready || !ok {
		return catalog.Logical{}, catalog.ErrUnresolved
	}
	// A displayable header and settings are not sufficient. A different
	// branch can still make independent receipt reconciliation impossible.
	if _, _, _, err := branch.BranchEvidence(); err != nil || proof.Check() != nil {
		return catalog.Logical{}, catalog.ErrUnresolved
	}
	return s.index.CommitDraftTail(ctx, op, instance, verified)
}

// Called after confirmed writer shutdown. A final flush may have created a
// publishable conversation. Otherwise both the ledger and the selected file
// must independently authorize disposal. An ambiguous shell stays fenced.
func (h *handle) finishPrivateDraft() bool {
	c := h.creation
	if c == nil || c.store == nil || c.key.ID == "" || h.routes.writer != nil || h.routes.cleanupFenced {
		return false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(h.s.ctx), 5*time.Second)
	defer cancel()
	m, ready, err := c.store.InspectDraft(ctx, c.key, c.cwd)
	if err == nil && ready && h.publishCreation(ctx, m) == nil {
		return false
	}
	if err == nil && !ready && h.s.index.CheckDraftDiscard(ctx, c.op) == nil && c.store.DiscardEmptyDraft(ctx, c.key, c.cwd) == nil {
		h.emptyRemoved()
		return true
	}
	if err == nil && !ready && !h.routes.hasDebt() {
		if row, e := h.s.bindDraftTail(ctx, c.op, c.instance, m); e == nil {
			h.attachCreation(row)
			if h.s.ctx.Err() == nil {
				h.reconcileIdleTail()
			}
			return false
		}
	}
	_ = h.s.index.MarkCreateUnknown(ctx, c.op)
	return false
}
