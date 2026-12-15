package daemon

import "testing"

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
