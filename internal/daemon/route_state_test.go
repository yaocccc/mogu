package daemon

import (
	"crypto/sha256"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// The clear_queue reply can overtake queue_update. A retry that still saw
// the old queue must not keep the stopped turn on its long backoff.
func TestPiStoppedQueueDrain(t *testing.T) {
	h := newHandle(&Server{}, "", "/fixture")
	h.client = &rpc.Client{}
	r := &h.routes
	r.turns = map[string][]catalog.Operation{"": {{ID: "run"}}}
	r.paused = true
	h.state.Steering = []string{"pending"}
	h.publish()
	require.That(t, h.snapshot.Meta.Busy, "paused queue without a settled event hid the running turn")
	p := &piSettlement{client: h.client, failed: true, delay: 10 * time.Second}
	r.piSettlement = p
	h.publish()
	require.That(t, !h.snapshot.Meta.Busy && r.inFlight(), "stopped turn should block dispatch, not display as running")

	// Hold a write receipt so the immediate recheck must wait locally.
	r.sending = &routeInput{}
	h.state.Steering = nil
	h.publish()
	require.That(t, p.waitingLocal && p.delay < time.Second && r.piSettlement.retryChan() != nil && h.snapshot.Meta.Busy, "draining the queue did not wake settlement or hid a pending write")
	r.sending = nil
	h.publish()
	require.That(t, h.snapshot.Meta.Status == proto.StatusIdle && r.inFlight(), "draining the queue reactivated or prematurely settled the turn")
	h.clearPiSettlement()
	require.That(t, r.piSettlement.retryChan() == nil, "stopped turn left a retry behind")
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
	result := proto.DequeueResult{FollowUp: []string{"same", "not routed"}}
	taken, rest := dequeuedOps(ops, queued, result)
	require.Thatf(t, slices.Equal(taken, ops[1:2]) && slices.Equal(rest, []catalog.Operation{ops[0], ops[2], ops[3]}), "taken %v, remaining %v", taken, rest)
}

// Evidence read while a client create was pending must not survive the
// recorded result, even if that read is still in flight. A fresh failure must
// still block.
func TestCreatedDeliveryEvidenceRefresh(t *testing.T) {
	h := &handle{logicalID: "l"}
	r, k := &h.routes, presentationKey{id: "l"}
	r.presentation = presentationCache{key: k, ready: true, cwdOK: true}
	r.deliveryChecked, r.deliveryBlocked = true, true
	sw, _ := h.routePresentation()
	require.That(t, sw == "blocked", "pending create evidence", sw)
	// Opened recorded while an earlier read is loading.
	r.presentation.loading = true
	h.invalidateDelivery()
	sw, intents := h.routePresentation()
	require.That(t, sw == "" && len(intents) == 0, "stale block or early intents", sw, intents)
	h.loadedEvidence(k, true, true)
	c := r.presentation
	require.That(t, !c.ready && !c.loading && !r.deliveryChecked, "in-flight result reinstalled", c, r.deliveryChecked)
	// The next presentation starts a fresh read; mirror that here.
	r.deliveryChecked, r.presentation.loading = true, true
	h.loadedEvidence(k, true, false)
	sw, _ = h.routePresentation()
	require.That(t, sw == "" && r.presentation.ready, "fresh evidence", sw)
	// A real unresolved delivery found by a fresh read still blocks.
	h.invalidateDelivery()
	r.deliveryChecked, r.presentation.loading = true, true
	h.loadedEvidence(k, true, true)
	sw, _ = h.routePresentation()
	require.That(t, sw == "blocked", "masked real block", sw)
	h.invalidateDelivery()
	r.deliveryChecked, r.presentation.loading = true, true
	h.loadedEvidence(k, false, false)
	sw, _ = h.routePresentation()
	require.That(t, sw == "blocked", "masked directory check", sw)
}
