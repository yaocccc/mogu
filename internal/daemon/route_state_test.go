package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/require"
)

func TestProjectionTracksDirectSubmission(t *testing.T) {
	h := &handle{logicalID: "l", availability: "available"}
	j := &routeInput{op: catalog.Operation{State: "registered"}}
	h.routes.sending = j
	require.That(t, h.routePresentation() == "preparing" && h.routes.sending == j)
	j.op.State = "send_attempting"
	require.That(t, h.routePresentation() == "dispatching" && h.routes.sending == j)
	h.routes.sending = nil
	require.That(t, h.routePresentation() == "")
}

func TestProjectionEvidenceOnlyOnPublish(t *testing.T) {
	idx, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	defer idx.Close()
	h := &handle{s: &Server{ctx: t.Context(), index: idx}, jobs: make(chan func(), 2)}
	defer h.ops.Wait()
	before := presentationCache{key: presentationKey{id: "old"}, read: evidenceCurrent, verdict: evidenceAllowed, applied: true}
	h.routes.presentation = before
	h.publish()
	require.That(t, h.routes.presentation == before, "anonymous publication changed evidence")

	h.logicalID = "new"
	_ = h.meta()
	_ = h.snapshot
	h.ops.Wait()
	require.That(t, h.routes.presentation == before && len(h.jobs) == 0, "projection scheduled or changed evidence", h.routes.presentation)

	h.publish()
	h.publish()
	h.ops.Wait()
	c := h.routes.presentation
	require.That(t, c.key.id == h.logicalID && c.verdict == evidenceUnknown && !c.applied, "stale evidence", c)
	require.That(t, c.read == evidenceLoading && c.reads == 1 && len(h.jobs) == 1, "expected one evidence read", c)
}

// Evidence read while a client create was pending must not survive the
// recorded result, even if that read is still in flight. A fresh failure must
// still block.
func TestCreatedDeliveryEvidenceRefresh(t *testing.T) {
	h := &handle{logicalID: "l", availability: "available"}
	r, k := &h.routes, presentationKey{id: "l"}
	r.presentation = presentationCache{key: k, read: evidenceCurrent, verdict: evidenceBlocked}

	sw := h.routePresentation()
	require.That(t, sw == "blocked", "pending create evidence", sw)
	// Opened recorded while an earlier read is loading.
	r.presentation.read = evidenceLoading
	h.invalidateDelivery()
	sw = h.routePresentation()
	require.That(t, sw == "" && r.presentation.verdict == evidenceUnknown, "stale delivery evidence", sw)
	r.presentation.loaded(k, true, true, false)
	c := r.presentation
	require.That(t, c.verdict == evidenceUnknown && c.read == evidenceDirty, "in-flight result reinstalled", c)
	// Even returning to the original key before the answer arrives must
	// not make the original read current again.
	r.presentation.read = evidenceLoading
	h.logicalID = "other"
	h.schedulePresentationEvidence()
	h.logicalID = k.id
	h.schedulePresentationEvidence()
	r.presentation.loaded(k, true, false, true)
	c = r.presentation
	require.That(t, c.verdict == evidenceUnknown && !c.applied && c.read == evidenceDirty, "stale authorization after key reuse", c)
	// The next publication starts a fresh read; mirror that here.
	r.presentation.read = evidenceLoading
	r.presentation.loaded(k, true, false, false)
	sw = h.routePresentation()
	require.That(t, sw == "" && r.presentation.verdict == evidenceAllowed, "fresh evidence", sw)
	// A real unresolved delivery found by a fresh read still blocks.
	h.invalidateDelivery()
	r.presentation.read = evidenceLoading
	r.presentation.loaded(k, true, true, false)
	sw = h.routePresentation()
	require.That(t, sw == "blocked", "masked real block", sw)
	h.invalidateDelivery()
	r.presentation.read = evidenceLoading
	r.presentation.loaded(k, false, false, false)
	sw = h.routePresentation()
	require.That(t, sw == "blocked", "masked directory check", sw)
}
