//go:build linux

package daemon_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestCodexToPiSystemSettingsWire(t *testing.T) {
	t.Setenv("MOGU_TEST_PI_SYSTEM", "1")
	e := queueEdgeFixture(t)
	src := e.newEdgeSession(e.cx, "source")
	e.submitCompleted(t, src.Session, e.cx, "source-turn", "Codex task", src.SelectionVersion)
	v := e.pick(src.Session, e.pi, src.SelectionVersion)
	e.submit(src.Session, e.pi, "switch", "Continue on Pi", v, "accepted")
	op := e.await(t, "switch", "completed")
	require.That(t, op.LogicalID == src.LogicalID && op.TargetLogicalID != "" && op.TargetLogicalID != src.LogicalID, op)
	m := coldEdge(t, e, op.TargetLogicalID)
	s := e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Items) >= 2 })
	require.That(t, !s.Meta.ReadOnly && m.Source == "pi" && len(s.Items) == 2 && s.Items[0].Role == "user" &&
		strings.Contains(s.Items[0].Text, "Codex task") && strings.HasSuffix(s.Items[0].Text, "Continue on Pi") &&
		s.Items[1].Role == "assistant" && s.Items[1].Text == "Fixture prompt completed", s.Items)
	e.submitCompleted(t, m.Session, e.pi, "followup", "Next task", m.SelectionVersion)
	e.stop()
	restartEdge(t, &e)
	m = coldEdge(t, e, op.TargetLogicalID)
	items := e.w.snapshot(m.Session).Items
	require.That(t, len(items) == 4 && items[0].Text == s.Items[0].Text && items[2].Text == "Next task", items)
	require.That(t, countTransferPrompt(t, e.root, "Continue on Pi") == 1 && countTransferPrompt(t, e.root, "Next task") == 1, "replayed Pi input")
}

func writeTransferModels(t *testing.T, agent string, contextWindow int) {
	t.Helper()
	writeJSON(t, filepath.Join(agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{map[string]any{"id": "fixture-model", "contextWindow": contextWindow}}}}})
}
