package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestHandoffStatusWhileIdle(t *testing.T) {
	h := newHandle(&Server{}, "", "")
	h.logicalID, h.availability = "l", "available"
	h.routes.presentation = presentationCache{key: presentationKey{id: "l"}, read: evidenceCurrent}
	require.That(t, h.routePresentation() == "", "initial check", h.routePresentation())
	h.routes.presentation.verdict = evidenceAllowed
	require.That(t, h.routePresentation() == "", "idle owner looked blocked")
	sending := &routeInput{}
	sending.op.State = "registered"
	h.routes.sending = sending
	require.That(t, h.routePresentation() == "preparing" && h.routes.sending == sending)
	sending.op.State = "send_attempting"
	require.That(t, h.routePresentation() == "dispatching" && h.routes.sending == sending)
	h.routes.sending = nil
	require.That(t, h.routePresentation() == "")
	h.availability = "missing"
	require.That(t, h.routePresentation() == "blocked", "missing owner")
	h.availability = "available"
	h.routes.presentation.verdict = evidenceBlocked
	if sw := h.routePresentation(); sw != "blocked" {
		t.Fatal("lost actual block", sw)
	}
}
