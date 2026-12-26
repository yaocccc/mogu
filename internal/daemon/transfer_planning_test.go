package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestHandoffStatusWhileIdle(t *testing.T) {
	t.Parallel()
	h := newHandle(&Server{}, "", "")
	h.logicalID, h.availability = "l", "available"
	h.routes.presentation = presentationCache{key: presentationKey{id: "l"}, read: evidenceCurrent}
	h.routes.paused = true
	sw, intents := h.routePresentation()
	require.That(t, sw == "" && len(intents) == 0, "initial check", sw, intents)
	h.routes.presentation.verdict = evidenceAllowed
	if sw, _ := h.routePresentation(); sw != "" {
		t.Fatal("empty paused queue looked blocked", sw)
	}
	enqueueInputs(t, &h.routes.queue, &routeInput{})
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
	h.routes.presentation.verdict = evidenceBlocked
	if sw, _ := h.routePresentation(); sw != "blocked" {
		t.Fatal("lost actual block", sw)
	}
}
