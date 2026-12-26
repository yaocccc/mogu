package daemon_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestAgyTurnUsageWire(t *testing.T) {
	base, cwd := t.TempDir(), t.TempDir()
	f, _ := startAgyFixture(t, filepath.Join(base, "state"), filepath.Join(base, ".gemini", "antigravity-cli"), cwd)
	c := f.connect(t)
	pv := callResult[proto.ModelsPreviewResult](c, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	route := findRoute(t, pv.Routes, "agy", "gemini-4-neon")
	opened := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{
		CreationID: "usage-create", Cwd: cwd, RouteID: route.RouteID, Thinking: "high",
	})
	h := opened.Session.Session
	c.snapshot(h)
	submit := func(op, text string) {
		st := callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
			Session: h, OperationID: op, RouteID: route.RouteID, Thinking: "high", Intent: "next", Text: text,
		})
		require.That(t, st.State == "send_attempting", st)
	}
	finish := func(op string, input, output float64) time.Time {
		t.Helper()
		waitOpState(t, c, op, func(s proto.OperationStatus) bool { return s.State == "completed" })
		snap := c.until(h, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy })
		w := snap.Meta.Working
		require.That(t, w.Present && w.LineOnly && !w.Active && !w.Ended.IsZero() && w.Turn == 0 && w.Input == input && w.Output == output, op, w)
		return w.Started
	}

	gate := filepath.Join(base, "release")
	submit("usage-live", "usage-hold:"+gate)
	snap := c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		st := s.Meta.Stats
		return st.ContextTokens != nil && *st.ContextTokens == 25 && st.ContextWindow == 1048576
	})
	live := snap.Meta.Working
	status := callResult[proto.OperationStatus](c, proto.MethodOperationsGet, proto.OperationRef{OperationID: "usage-live"})
	require.That(t, status.State == "send_attempting", status)
	require.NoError(t, os.WriteFile(gate, nil, 0o600))
	require.That(t, live.Active && live.LineOnly && !live.Started.IsZero() && live.Turn == 0 && live.Input == 30 && live.Output == 10, live)
	require.That(t, finish("usage-live", 30, 10).Equal(live.Started), "usage reset clock")

	submit("usage-result", "usage-result")
	finish("usage-result", 22693, 126)
	for _, op := range []string{"usage-malformed", "usage-missing"} {
		submit(op, op)
		finish(op, 0, 0)
	}
}
