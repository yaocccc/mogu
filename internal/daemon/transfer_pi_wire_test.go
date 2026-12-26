//go:build linux

package daemon_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func countTransferPrompt(t *testing.T, root, suffix string) int {
	t.Helper()
	raw, e := os.ReadFile(filepath.Join(root, "wire.jsonl"))
	require.NoError(t, e)
	n := 0
	for _, line := range bytes.Split(raw, []byte("\n")) {
		var row struct {
			Command struct{ Type, Message string }
		}
		if json.Unmarshal(line, &row) == nil && row.Command.Type == "prompt" && strings.HasSuffix(row.Command.Message, suffix) {
			n++
		}
	}
	return n
}

func TestCodexToPiSystemSettingsWire(t *testing.T) {
	t.Parallel()
	e := edgeBackendFixture(t, func(c *daemon.Config) {
		withFixtureEnv(t, c, map[string]string{"MOGU_TEST_PI_SYSTEM": "1"})
	})
	src := e.newEdgeSession(e.cx, "source")
	e.submitCompleted(t, src.Session, e.cx, "source-turn", "Codex task")
	draft := callResult[proto.SessionHandoffResult](e.w, proto.MethodSessionHandoff, proto.SessionHandoffParams{
		Session: src.Session, TargetBackend: "pi",
	})
	require.That(t, draft.TargetBackend == "pi" && strings.Contains(draft.Text, "Codex task"), draft)
	m := e.newEdgeSession(e.pi, "handoff-pi")
	e.submitCompleted(t, m.Session, e.pi, "switch", draft.Text+"Continue on Pi")
	s := e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Availability == "available" && len(s.Items) >= 2
	})
	require.That(t, s.Meta.LogicalID == m.LogicalID && m.LogicalID != src.LogicalID, "transfer target identity mismatch")
	require.Thatf(t, s.Meta.Source == "pi" && !s.Meta.ReadOnly, "target source=%q availability=%q readOnly=%t",
		s.Meta.Source, s.Meta.Availability, s.Meta.ReadOnly)
	require.Thatf(t, len(s.Items) == 2, "target items=%d, want 2", len(s.Items))
	user, assistant := s.Items[0], s.Items[1]
	require.Thatf(t, user.Role == "user" && assistant.Role == "assistant", "target roles=%q, %q", user.Role, assistant.Role)
	require.That(t, strings.Contains(user.Text, "Codex task"), "handoff missing source task")
	require.That(t, strings.HasSuffix(user.Text, "Continue on Pi"), "handoff suffix mismatch")
	require.That(t, assistant.Text == "Fixture prompt completed", "assistant response mismatch")
	e.submitCompleted(t, m.Session, e.pi, "followup", "Next task")
	e.stop()
	restartEdge(t, &e)
	reopened := coldEdge(t, e, m.LogicalID)
	items := e.w.snapshot(reopened.Session).Items
	require.Thatf(t, len(items) == 4, "restarted target items=%d, want 4", len(items))
	require.That(t, items[0].Text == user.Text, "handoff mismatch after restart")
	require.That(t, items[2].Text == "Next task", "followup mismatch after restart")
	require.That(t, countTransferPrompt(t, e.root, "Continue on Pi") == 1 && countTransferPrompt(t, e.root, "Next task") == 1, "replayed Pi input")
}

func writeTransferModels(t *testing.T, agent string, contextWindow int) {
	t.Helper()
	writeJSON(t, filepath.Join(agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{map[string]any{"id": "fixture-model", "contextWindow": contextWindow}}}}})
}
