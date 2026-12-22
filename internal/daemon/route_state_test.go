package daemon

import (
	"crypto/sha256"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// The clear_queue reply can overtake queue_update. A retained stopped
// turn must wake on the reply, but still needs independent idle evidence.
func TestPiStoppedQueueDrain(t *testing.T) {
	h := liveDisplayHandle(t)
	r := &h.routes
	r.sending, r.unkeyedStarted = nil, false
	r.turns = map[string][]catalog.Operation{"": {{ID: "run"}, {ID: "queued", Intent: "steer"}}}
	r.nativeQueued = map[string][sha256.Size]byte{"queued": sha256.Sum256([]byte("pending"))}
	r.paused = true
	h.publish()
	require.That(t, h.snapshot.Meta.Busy, "paused queue without a settled event hid the running turn")

	p := &routeSettlement{
		w: r.writer, epoch: r.epoch, primaryQueue: true,
		ids:       map[string]bool{"run": true, "queued": true},
		stopQueue: &driver.QueueSnapshot{Steering: []string{"pending"}},
	}
	r.settle = p
	h.probeRouteSettlement()
	require.That(t, p.probe == probeHeld && p.retained && p.retry == nil && p.retryChan() == nil && slices.Equal(h.snapshot.Meta.Steering, []string{"pending"}), "stopped queue was not retained")
	require.That(t, !h.snapshot.Meta.Busy && r.inFlight() && r.unkeyedSteerTarget() == "", "stopped turn should block dispatch, not display as running")

	// Hold a write receipt so the immediate recheck must wait locally.
	d := h.beginWithdrawal()
	r.sending = &routeInput{}
	h.finishWithdrawal(&peer{ctx: t.Context(), out: make(chan outgoing, 1)}, 1, d, driver.QueueSnapshot{}, nil)
	require.That(t, len(r.nativeQueued) == 0 && p.probe == probeBackoff && p.retained && p.delay < time.Second && r.settle.retryChan() != nil && h.snapshot.Meta.Busy, "draining the queue did not wake settlement or hid a pending write")
	r.sending = nil
	h.publish()
	require.That(t, h.snapshot.Meta.Status == proto.StatusIdle && r.inFlight() && len(r.turns[""]) == 2, "draining the queue reactivated or prematurely settled the turn")
	h.clearRouteSettlement()
	require.That(t, r.settle.retryChan() == nil, "stopped turn left a retry behind")
}

func TestDequeueOnlyMatchesQueueTailBeforeClear(t *testing.T) {
	ops := []catalog.Operation{
		{ID: "consumed", Intent: "followUp"},
		{ID: "withdrawn", Intent: "followUp"},
		{ID: "other-intent", Intent: "steer"},
		{ID: "after-clear", Intent: "followUp"},
	}
	same := sha256.Sum256([]byte("same"))
	queued := map[string][sha256.Size]byte{"consumed": same, "withdrawn": same, "other-intent": same}
	result := driver.QueueSnapshot{FollowUp: []string{"same", "not routed"}}
	taken, rest := matchNativeQueue(ops, queued, result)
	require.Thatf(t, slices.Equal(taken, ops[1:2]) && slices.Equal(rest, []catalog.Operation{ops[0], ops[2], ops[3]}), "taken %v, remaining %v", taken, rest)
}

func TestProjectionPreservesPausePreviewUntilPublish(t *testing.T) {
	h := &handle{s: &Server{}}
	h.routes.live.pausePreview = true
	require.That(t, !h.meta().QueuePaused && h.routes.live.pausePreview, "idle metadata consumed the preview")
	h.publish()
	require.That(t, !h.routes.live.pausePreview, "idle publication retained the preview")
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
	_ = h.captureSnapshot()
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

	sw, _ := h.routePresentation()
	require.That(t, sw == "blocked", "pending create evidence", sw)
	// Opened recorded while an earlier read is loading.
	r.presentation.read = evidenceLoading
	h.invalidateDelivery()
	sw, intents := h.routePresentation()
	require.That(t, sw == "" && len(intents) == 0, "stale block or early intents", sw, intents)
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
	sw, _ = h.routePresentation()
	require.That(t, sw == "" && r.presentation.verdict == evidenceAllowed, "fresh evidence", sw)
	// A real unresolved delivery found by a fresh read still blocks.
	h.invalidateDelivery()
	r.presentation.read = evidenceLoading
	r.presentation.loaded(k, true, true, false)
	sw, _ = h.routePresentation()
	require.That(t, sw == "blocked", "masked real block", sw)
	h.invalidateDelivery()
	r.presentation.read = evidenceLoading
	r.presentation.loaded(k, false, false, false)
	sw, _ = h.routePresentation()
	require.That(t, sw == "blocked", "masked directory check", sw)
}
