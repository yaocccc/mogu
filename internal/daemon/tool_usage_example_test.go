package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

// EnableWorkerUsageExample installs the opt-in example only in a test daemon.
func EnableWorkerUsageExample(t *testing.T, cfg *Config) {
	t.Helper()
	example, err := os.ReadFile("../../examples/plugins/worker.lua")
	require.NoError(t, err)
	dir := filepath.Join(cfg.StateDir, "plugins")
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "worker.lua"), example, 0600))
	cfg.Plugins = []string{"worker"}
}

func workerUsageServer(t *testing.T) *Server {
	t.Helper()
	s := &Server{ctx: t.Context(), cfg: Config{StateDir: t.TempDir()}}
	EnableWorkerUsageExample(t, &s.cfg)
	s.initPlugins()
	t.Cleanup(s.plugins.manager.Close)
	require.That(t, s.plugins.toolViews().Has("pi", "worker"), "example did not register a Pi view")
	return s
}

// Evaluate the actual example through the generic host accounting hooks.
func TestToolUsageExampleKeysAndOrdering(t *testing.T) {
	u := newToolUsage(workerUsageServer(t).plugins.toolViews(), "pi")
	_, w := newPiToolActor(u)
	obs := func(s string) { w.Apply(json.RawMessage(s), time.Time{}) }
	// Batch id falls back to the origin call, then the result's and event's call id.
	obs(`{"type":"tool_execution_end","toolName":"worker","toolCallId":"evt","result":{"details":{"kind":"worker-ui","tasks":[{"index":0,"usage":{"output":5,"turns":1,"lastInput":10}}]}}}`)
	obs(`{"type":"tool_execution_end","toolName":"worker","toolCallId":"other","result":{"details":{"kind":"worker-ui","originToolCallId":"orig","tasks":[{"index":0,"usage":{"output":3,"turns":1,"lastInput":4}}]}}}`)
	obs(`{"type":"message_end","message":{"role":"toolResult","toolName":"worker","toolCallId":"orig","details":{"kind":"worker-ui","tasks":[{"index":0,"usage":{"output":3,"turns":1,"lastInput":4}}]}}}`)
	in, out := u.Totals()
	require.Thatf(t, in == 14 && out == 8, "got ↑%v ↓%v", in, out)
	// Output never regresses; malformed and negative values count as zero.
	obs(`{"type":"tool_execution_update","toolCallId":"evt","partialResult":{"details":{"kind":"worker-ui","tasks":[{"index":0,"usage":{"output":2,"turns":1,"lastInput":-3}}]}}}`)
	obs(`{"type":"tool_execution_update","toolName":"worker","partialResult":"garbage"}`)
	obs(`not json`)
	in, out = u.Totals()
	require.Thatf(t, in == 4 && out == 8, "got ↑%v ↓%v", in, out)
	// Results without any identifier are ignored.
	obs(`{"type":"message_end","message":{"role":"toolResult","toolName":"worker","details":{"kind":"worker-ui","tasks":[{"index":0,"usage":{"output":50}}]}}}`)
	_, out = u.Totals()
	require.Thatf(t, out == 8, "anonymous snapshot counted: %v", out)
}

func TestToolUsageExampleLiveSnapshots(t *testing.T) {
	views := workerUsageServer(t).plugins.toolViews()
	raw := json.RawMessage(`{"kind":"worker-ui","originToolCallId":"original","tasks":[
 {"index":0,"status":"running","usage":{"turns":5,"output":300}},
 {"index":3,"status":"completed","usage":{"turns":2,"lastInput":10},"result":{"execution":{"usage":{"turns":3,"input":100}}}}]}`)
	tasks := views.Usage("pi", "worker", "continue", raw)
	require.That(t, len(tasks) == 2, tasks)
	require.That(t, tasks[0].ID == "original:0" && tasks[0].Turns == 5 && tasks[0].Output == 300, tasks)
	require.That(t, tasks[1].ID == "original:3" && tasks[1].Turns == 2 && tasks[1].Input == 10, tasks)
	got := views.Usage("pi", "other", "id", raw)
	require.That(t, len(got) == 0, got)
}
