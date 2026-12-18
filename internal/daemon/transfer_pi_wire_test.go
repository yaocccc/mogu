//go:build linux

package daemon_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Checks the legacy mixed timeline when Pi writes system settings.
func TestCodexToPiSystemSettingsWire(t *testing.T) {
	t.Setenv("MOGU_TEST_PI_SYSTEM", "1")
	e := legacyQueueEdgeFixture(t)
	opened := callResult[proto.SessionOpened](e.w, "session.new", map[string]string{"creationId": "source", "routeId": e.cx, "cwd": e.root})
	m := opened.Session
	e.submit(m.Session, e.cx, "source-turn", "Codex task", m.SelectionVersion, "accepted")
	e.await(t, "source-turn", "completed")
	v := e.pick(m.Session, e.pi, m.SelectionVersion)
	e.submit(m.Session, e.pi, "switch", "Continue on Pi", v, "accepted")
	e.await(t, "switch", "completed")
	// A completed operation can precede publication of the Pi timeline.
	s := e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool {
		for _, item := range s.Items {
			require.Thatf(t, item.HistoryGap == "", "history gap after switching to Pi: %s", item.HistoryGap)
		}
		return len(s.Items) >= 4
	})
	require.Thatf(t, !(s.Meta.ReadOnly) && len(s.Items) == 4 && s.Items[0].Text == "Codex task" && s.Items[2].Source == "pi" && s.Items[2].Role == "user" && s.Items[2].Text == "Continue on Pi" && s.Items[3].Role == "assistant" && s.Items[3].Text == "Fixture prompt completed", "readOnly=%v, items=%v", s.Meta.ReadOnly, s.Items)
	e.submit(m.Session, e.pi, "followup", "Next task", v, "accepted")
	e.await(t, "followup", "completed")
}

func writeTransferModels(t *testing.T, agent string, contextWindow int) {
	t.Helper()
	writeJSON(t, filepath.Join(agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{map[string]any{"id": "fixture-model", "contextWindow": contextWindow}}}}})
}

// Legacy segmented writer with a fresh Pi target. For current round
// trips see TestNativeHandoffIndependentHistory.
func TestMultiBackendDispatchFreshPiWire(t *testing.T) {
	testPiRoundTrip(t, false)
}

// Legacy segmented writer, starting on Pi and resuming its original file.
func TestMultiBackendPiDispatchHandoffWire(t *testing.T) {
	testPiRoundTrip(t, true)
}

// Run 10 turns on the original backend, 5 on the other, then 3 back on the first.
func testPiRoundTrip(t *testing.T, piFirst bool) {
	t.Helper()
	first, second, creation := "a", "pi", "initial"
	input, answer, reply, operation := "turn %d", "answer %d", "reply-%d", "turn %d"
	config := drivertest.Config{Namespace: "local", ContextBytes: 65536, Models: []driver.Model{{Provider: "p", ID: "A"}}}
	if piFirst {
		first, second, creation = "pi", "b", "pi-first"
		input, answer, reply, operation = "request %d", "reply %d", "a%d", "pi-handoff-%d"
		config.Namespace = "test-B"
		config.Models = []driver.Model{{Provider: "local", ID: "B"}}
	}
	for n := 1; n <= 18; n++ {
		if !piFirst || n >= 11 && n <= 15 {
			config.PublicHistory = append(config.PublicHistory, fmt.Sprintf(input, n), fmt.Sprintf(answer, n))
		}
	}
	fake := &captureRouteFake{drivertest.New(config), make(chan driver.Binding, 2)}
	f := setupWith(t, "testdata/handoff_pi.py", func(c *daemon.Config) {
		*c = daemon.LegacyTransfers(*c)
		p, e := pi.New(pi.Config{Bin: c.Pi, AgentDir: c.AgentDir})
		require.NoError(t, e)
		a := driver.Instance{ID: "a", Kind: "fake", Health: driver.Ready, Driver: fake}
		b := driver.Instance{ID: "pi", Kind: "pi", Driver: p, Health: driver.Ready}
		if piFirst {
			a.ID = "b"
			b.Capabilities = driver.Capabilities{SetModel: true, SetThinking: true}
			a, b = b, a
		}
		c.Backends, e = driver.NewRegistry(a, b)
		require.NoError(t, e)
		c.NoPlanUsage = true
		writeTransferModels(t, c.AgentDir, 200000)
	})
	w := recoveryPeer(t, f)
	routes := w.routesByBackend(f.root)
	open := callResult[proto.SessionOpened](w, "session.new", map[string]string{"creationId": creation, "cwd": f.root, "routeId": routes[first]})
	path, h := open.Session.File, open.Session.Session
	meta := w.snapshot(h).Meta
	v := meta.SelectionVersion
	var binding driver.Binding
	for n := 1; n <= 18; n++ {
		id := fmt.Sprintf(operation, n)
		if n == 11 || n == 16 {
			first, second = second, first
			pick := callResult[proto.SelectionResult](w, "session.selectRoute", map[string]any{"session": h, "routeId": routes[first], "expectedSelectionVersion": v})
			v = pick.SelectionVersion
		}
		op := callResult[proto.OperationStatus](w, "session.submit", map[string]any{"session": h, "routeId": routes[first], "operationId": id, "intent": "next", "text": fmt.Sprintf(input, n), "expectedSelectionVersion": v})
		require.Thatf(t, op.State == "accepted", "turn %d: %+v", n, op)
		if first != "pi" {
			if n == 1 || n == 11 || n == 16 {
				binding = <-fake.opened
			}
			require.NoError(t, fake.AppendAssistant(binding.Source().Key, op.NativeReceipt, fmt.Sprintf(reply, n), fmt.Sprintf(answer, n)))
			require.NoError(t, fake.Emit(binding, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}))
		}
		w.waitCompleted(t, &op, id, 3*time.Second, fmt.Sprintf("terminal %d", n))
	}
	w.call("session.open", map[string]string{"logicalId": meta.LogicalID}, &open)
	// A handle that owns a writer confirms its last finished turn asynchronously;
	// reopening it joins that live projection.
	snap := w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Items) >= 36 })
	require.That(t, len(snap.Items) == 36, len(snap.Items))
	for n, i := range snap.Items {
		require.Thatf(t, n%2 != 0 || i.Text == fmt.Sprintf(input, n/2+1), "incorrect projected input %d", n)
		if piFirst {
			require.That(t, !strings.Contains(i.Text, "Historical reference only;"), "wrapper in projection")
		}
	}
	if piFirst {
		raw, e := os.ReadFile(path)
		require.NoError(t, e)
		require.That(t, strings.Count(string(raw), "Historical reference only;") == 1 && starts(t, f.root) == 2, "native resume/dispatch count")
	} else {
		require.That(t, fake.Counts().NativeSends == 13 && fake.Counts().Created == 1 && starts(t, f.root) == 1, "unexpected projected history or extra creation")
	}
}
