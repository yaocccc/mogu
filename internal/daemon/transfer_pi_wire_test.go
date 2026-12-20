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
	require.That(t, op.LogicalID == src.LogicalID && op.TargetLogicalID != "" && op.TargetLogicalID != src.LogicalID, "invalid transfer source or target identity")
	m := coldEdge(t, e, op.TargetLogicalID)
	s := e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Availability == "available" && len(s.Items) >= 2
	})
	require.That(t, s.Meta.LogicalID == op.TargetLogicalID, "transfer target identity mismatch")
	require.Thatf(t, s.Meta.Source == "pi" && !s.Meta.ReadOnly, "target source=%q availability=%q readOnly=%t",
		s.Meta.Source, s.Meta.Availability, s.Meta.ReadOnly)
	require.Thatf(t, len(s.Items) == 2, "target items=%d, want 2", len(s.Items))
	user, assistant := s.Items[0], s.Items[1]
	require.Thatf(t, user.Role == "user" && assistant.Role == "assistant", "target roles=%q, %q", user.Role, assistant.Role)
	require.That(t, strings.Contains(user.Text, "Codex task"), "handoff missing source task")
	require.That(t, strings.HasSuffix(user.Text, "Continue on Pi"), "handoff suffix mismatch")
	require.That(t, assistant.Text == "Fixture prompt completed", "assistant response mismatch")
	e.submitCompleted(t, m.Session, e.pi, "followup", "Next task", s.Meta.SelectionVersion)
	e.stop()
	restartEdge(t, &e)
	m = coldEdge(t, e, op.TargetLogicalID)
	items := e.w.snapshot(m.Session).Items
	require.Thatf(t, len(items) == 4, "restarted target items=%d, want 4", len(items))
	require.That(t, items[0].Text == user.Text, "handoff mismatch after restart")
	require.That(t, items[2].Text == "Next task", "followup mismatch after restart")
	require.That(t, countTransferPrompt(t, e.root, "Continue on Pi") == 1 && countTransferPrompt(t, e.root, "Next task") == 1, "replayed Pi input")
}

func writeTransferModels(t *testing.T, agent string, contextWindow int) {
	t.Helper()
	writeJSON(t, filepath.Join(agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{map[string]any{"id": "fixture-model", "contextWindow": contextWindow}}}}})
}
