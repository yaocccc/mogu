package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestHandoffStatusWhileIdle(t *testing.T) {
	h := &handle{logicalID: "l", availability: "available"}
	h.routes.deliveryChecked = true
	h.routes.presentation = presentationCache{key: presentationKey{id: "l"}, cwdOK: true}
	h.routes.paused = true
	sw, intents := h.routePresentation()
	require.That(t, sw == "" && len(intents) == 0, "initial check", sw, intents)
	h.routes.presentation.ready = true
	if sw, _ := h.routePresentation(); sw != "" {
		t.Fatal("empty paused queue looked blocked", sw)
	}
	h.routes.queue = []*routeInput{{}}
	if sw, _ := h.routePresentation(); sw != "blocked" {
		t.Fatal("paused queue", sw)
	}
	h.routes.paused = false
	if sw, _ := h.routePresentation(); sw != "waiting" {
		t.Fatal("waiting queue", sw)
	}
	h.availability = "missing"
	if sw, intents := h.routePresentation(); sw != "blocked" || len(intents) != 0 {
		t.Fatal("missing owner", sw, intents)
	}
	h.availability = "available"
	h.routes.deliveryBlocked = true
	if sw, _ := h.routePresentation(); sw != "blocked" {
		t.Fatal("lost actual block", sw)
	}
}
