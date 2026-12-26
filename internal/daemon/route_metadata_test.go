//go:build linux

package daemon_test

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestPiControllerDraftMetadataWire(t *testing.T) {
	t.Parallel()
	// Inspect exactly the first subscription, without waiting for an event
	// or a prompt to fill in the writer's effective settings.
	m := piScenarioFixture(t, "NewSend", 1).view.Meta
	require.That(t, m.Model.Provider == "test" && m.Model.ID == "fixture-model" &&
		m.Model.Name == "fixture-model" && m.Model.ContextWindow == 200000 && m.Thinking == "medium", m.Model, m.Thinking)
	s := m.Stats
	require.That(t, s.Total == 200 && s.Input == 120 && s.Output == 80 && s.HasCost && s.Cost == .125 &&
		s.ContextWindow == 200000 && s.ContextTokens != nil && *s.ContextTokens == 200 &&
		s.ContextPercent != nil && *s.ContextPercent == .1, s)
}
