package daemon

import (
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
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
	if !h.snapshot.Meta.Busy {
		t.Fatal("paused queue without a settled event hid the running turn")
	}
	p := &piSettlement{client: h.client, failed: true, delay: 10 * time.Second}
	r.piSettlement = p
	h.publish()
	if h.snapshot.Meta.Busy || !r.inFlight() {
		t.Fatal("stopped turn should block dispatch, not display as running")
	}

	// Hold a write receipt so the immediate recheck must wait locally.
	r.sending = &routeInput{}
	h.state.Steering = nil
	h.publish()
	if !p.waitingLocal || p.delay >= time.Second || r.piRetry == nil || !h.snapshot.Meta.Busy {
		t.Fatal("draining the queue did not wake settlement or hid a pending write")
	}
	r.sending = nil
	h.publish()
	if h.snapshot.Meta.Status != proto.StatusIdle || !r.inFlight() {
		t.Fatal("draining the queue reactivated or prematurely settled the turn")
	}
}

// Evidence read while a client create was pending must not survive the
// recorded result, even if that read is still in flight. A fresh failure must
// still block.
func TestCreatedDeliveryEvidenceRefresh(t *testing.T) {
	h := &handle{logicalID: "l"}
	r, k := &h.routes, presentationKey{id: "l"}
	r.presentation = presentationCache{key: k, ready: true, cwdOK: true}
	r.deliveryChecked, r.deliveryBlocked = true, true
	if sw, _ := h.routePresentation(); sw != "blocked" {
		t.Fatal("pending create evidence", sw)
	}
	// Opened recorded while an earlier read is loading.
	r.presentation.loading = true
	h.invalidateDelivery()
	if sw, intents := h.routePresentation(); sw != "" || len(intents) > 0 {
		t.Fatal("stale block or early intents", sw, intents)
	}
	h.loadedEvidence(k, true, true)
	if c := r.presentation; c.ready || c.loading || r.deliveryChecked {
		t.Fatal("in-flight result reinstalled", c, r.deliveryChecked)
	}
	// The next presentation starts a fresh read; mirror that here.
	r.deliveryChecked, r.presentation.loading = true, true
	h.loadedEvidence(k, true, false)
	if sw, _ := h.routePresentation(); sw != "" || !r.presentation.ready {
		t.Fatal("fresh evidence", sw)
	}
	// A real unresolved delivery found by a fresh read still blocks.
	h.invalidateDelivery()
	r.deliveryChecked, r.presentation.loading = true, true
	h.loadedEvidence(k, true, true)
	if sw, _ := h.routePresentation(); sw != "blocked" {
		t.Fatal("masked real block", sw)
	}
	h.invalidateDelivery()
	r.deliveryChecked, r.presentation.loading = true, true
	h.loadedEvidence(k, false, false)
	if sw, _ := h.routePresentation(); sw != "blocked" {
		t.Fatal("masked directory check", sw)
	}
}
