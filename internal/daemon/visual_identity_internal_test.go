package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestProjectionUnpublishedBackendIDAndOwnershipIndependentOfModel(t *testing.T) {
	t.Parallel()
	// Before native publication (h.source == ""), SessionInfo.BackendID exposes
	// the reserved creation owner without populating Source prematurely.
	h := &handle{
		id: "h1",
		creation: &sessionCreation{
			instance: "pi",
		},
	}
	h.state.Model = view.ModelInfo{Provider: "anthropic", ID: "claude-sonnet-4", Name: "Claude Sonnet 4"}
	meta := h.meta()
	require.That(t, meta.Source == "" && meta.BackendID == "pi", meta.SessionInfo)
	require.That(t, meta.Model.Provider == "anthropic", meta.Model)

	// Once native history is published (h.source != ""), Source identifies the
	// owning backend and BackendID is omitted (never derived from Model.Provider).
	h.creation = nil
	h.source = "pi"
	meta = h.meta()
	require.That(t, meta.Source == "pi" && meta.BackendID == "", meta.SessionInfo)
	require.That(t, meta.Model.Provider == "anthropic", meta.Model)
}

func TestBackendIdentitiesMissingUnavailableAndInvalidLogoSanitization(t *testing.T) {
	t.Parallel()
	reg, err := driver.NewRegistry(
		driver.Instance{ID: "pi", Kind: "pi", Label: "Pi", Health: driver.Unavailable, HealthReason: "offline"},
		driver.Instance{ID: "custom", Kind: "unknown-driver", Label: "Custom", Short: "bad\x1b[31m", Logo: "<svg>evil</svg>", Health: driver.Unavailable},
	)
	require.NoError(t, err)
	got := backendIdentities(reg)
	// Unavailable known backend still exposes safe defaults without starting a process.
	require.That(t, got["pi"].Name == "Pi" && got["pi"].Short == "π" && got["pi"].Logo == "block-monogram", got["pi"])
	// Invalid Short and invalid Logo are stripped safely.
	require.That(t, got["custom"].Name == "Custom" && got["custom"].Short == "" && got["custom"].Logo == "", got["custom"])

	// quotaDisplay strips invalid/malicious Logo references while keeping valid ones.
	footer, card := quotaDisplay([]view.PlanQuota{
		{InstanceID: "a", Label: "Valid", Short: "❯", Logo: "hex-knot", WindowMinutes: 10080, RemainingPercent: new(80.0)},
		{InstanceID: "a", Label: "Evil", Short: "E1", Logo: "../evil.svg", WindowMinutes: 10080, RemainingPercent: new(40.0)},
	})
	require.That(t, footer != nil && card != nil && len(footer.Meters) == 2, footer)
	require.That(t, footer.Meters[0].Logo == "hex-knot" && footer.Meters[0].Short == "❯", footer.Meters[0])
	require.That(t, footer.Meters[1].Logo == "" && footer.Meters[1].Short == "E1", footer.Meters[1])
}
