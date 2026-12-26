package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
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

func workerExampleViews(t *testing.T) *toolview.Registry {
	t.Helper()
	var views *toolview.Registry
	synctest.Test(t, func(t *testing.T) {
		views = workerUsageServer(t).plugins.toolViews()
	})
	return views
}

// Evaluate the actual example through the generic host accounting hooks.
func TestToolUsageExampleKeysAndOrdering(t *testing.T) {
	t.Parallel()
	u := newToolUsage(workerExampleViews(t), "pi")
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

func TestToolUsageExampleOnlyReportedFinalTasks(t *testing.T) {
	t.Parallel()
	read := activityReader(workerExampleViews(t), "pi")
	raw := json.RawMessage(`{"kind":"worker-ui","originToolCallId":"original","finishedAt":1786873893852,"tasks":[
 {"index":0,"status":"running","usage":{"turns":5,"output":300}},
 {"index":1,"status":"failed","modelId":"provider/family/model","usage":{"turns":2,"input":10}},
 {"index":2,"status":"blocked","usage":{"turns":0,"input":0}},
 {"index":3,"status":"completed","modelId":"provider/requested","usage":{"turns":999},"result":{"execution":{"actual_model_id":"provider/real","usage":{"turns":3,"cacheRead":12}}}},
 {"index":4,"status":"cancelled","finishedAt":1786873893000,"usage":{"turns":1},"result":{"execution":{"usage":null}}},
 {"index":5,"status":"blocked","usage":{"turns":2}}]}`)
	tasks := read("worker", "continue", raw)
	require.That(t, len(tasks) == 4, tasks)
	require.That(t, tasks[0].ID == "original:1" && tasks[0].Turns == 2 && tasks[0].Model == "family/model", tasks)
	require.That(t, tasks[1].Turns == 3 && tasks[1].Model == "real" && tasks[1].At.UnixMilli() == 1786873893852, tasks)
	require.That(t, tasks[2].ID == "original:4" && tasks[2].Turns == 1 && tasks[2].At.UnixMilli() == 1786873893000, tasks)
	require.That(t, tasks[3].ID == "original:5" && tasks[3].Turns == 2, tasks)
	got := read("other", "id", raw)
	require.That(t, len(got) == 0, got)
	got = read("worker", "original", json.RawMessage(`{"kind":"worker-ui","tasks":[{"index":0,"status":"completed","usage":{"turns":1}}]}`))
	require.That(t, len(got) == 1 && got[0].ID == "original:0" && got[0].At.IsZero(), got)
}

func TestToolUsageExampleHistoryBackfillAndReplay(t *testing.T) {
	t.Parallel()
	views := workerExampleViews(t)
	root, ledger := t.TempDir(), t.TempDir()
	project := "/parent"
	dir := filepath.Join(root, "sessions", "p")
	require.NoError(t, os.MkdirAll(dir, 0700))
	now := time.Date(2026, 5, 10, 0, 5, 0, 0, time.FixedZone("local", 8*3600))
	prev := now.Add(-10 * time.Minute)
	file := filepath.Join(dir, "session.jsonl")
	header := `{"type":"session","id":"parent","cwd":"/parent"}`
	record := func(id string, msg string) string {
		return fmt.Sprintf(`{"type":"message","id":%q,"timestamp":%q,"message":%s}`, id, now.Format(time.RFC3339), msg)
	}
	result := func(call string, index int, at time.Time, turns, input int) string {
		return fmt.Sprintf(`{"role":"toolResult","toolName":"worker","toolCallId":%q,"details":{"kind":"worker-ui","batchId":"stable","tasks":[{"index":%d,"finishedAt":%d,"status":"completed","usage":{"turns":999,"input":99999},"result":{"execution":{"actual_model_id":"provider/child","usage":{"turns":%d,"input":%d,"output":1,"cacheRead":10,"cacheWrite":2}}}}]}}`, call, index, at.UnixMilli(), turns, input)
	}
	entries := []string{record("q", `{"role":"user","content":"hello"}`), record("a", `{"role":"assistant","model":"parent-model","usage":{"input":2,"output":2,"cacheRead":0,"cacheWrite":0}}`), record("r1", result("call", 0, prev, 6, 3)), record("r2", result("call", 1, now, 9, 7)), record("again", result("continue", 1, now, 9, 7))}
	write := func(path, body string) {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte(body+"\n"), 0600))
	}
	write(file, header+"\n"+strings.Join(entries, "\n"))
	// Same IDs inherited by a fork; the originating parent receives attribution.
	fork := filepath.Join(dir, "fork.jsonl")
	write(fork, fmt.Sprintf(`{"type":"session","id":"fork","cwd":"/fork","parentSession":%q}`, file)+"\n"+strings.Join(entries, "\n"))
	scan := func(registry *toolview.Registry, day time.Time) session.ActivityWindow {
		t.Helper()
		w, _, err := (session.ActivityCache{ToolActivity: toolActivity(registry)}).RefreshDashboard(context.Background(), dashboardTestSource(root, ledger).Reader, ledger, day, nil)
		require.NoError(t, err)
		return w
	}
	base := scan((&Server{}).plugins.toolViews(), now)
	require.That(t, base.Stats.TodayTurns == 1 && base.Stats.Input == 2, base.Stats)
	check := func(w session.ActivityWindow) {
		t.Helper()
		s := w.Stats
		if w.Counts[w.TodayIndex] != 10 || w.Counts[w.TodayIndex-1] != 6 || s.TodayTurns != 10 || s.TodaySessions != 1 || s.TodayProjects != 1 || !reflect.DeepEqual(s.Projects, []session.ActivityCount{{Name: project, Count: 16}}) || !reflect.DeepEqual(s.Models, []session.ActivityCount{{Name: "child", Count: 15}, {Name: "parent-model", Count: 1}}) || s.Input != 12 || s.Output != 4 || s.CacheRead != 20 || s.CacheWrite != 4 || s.CacheHit == nil || *s.CacheHit != float64(20)/36 {
			t.Fatalf("turns %v; stats %+v", w.Counts[w.TodayIndex-1:w.TodayIndex+1], s)
		}
	}
	check(scan(views, now))
	memory, _, err := (session.ActivityCache{ToolActivity: toolActivity(views)}).Refresh(context.Background(), dashboardTestSource(root, ledger).Reader, now)
	require.NoError(t, err)
	check(memory)
	// Disabling the plugin stops new projections but never discards receipts.
	check(scan(toolview.New(), now))
	check(scan(views, now))
	require.NoError(t, os.RemoveAll(dir))
	check(scan(views, now))
	later := scan(views, now.AddDate(0, 0, 7))
	require.That(t, !later.Stats.UsageRecorded && len(later.Stats.Models) == 0 && later.Counts[later.TodayIndex-7] == 10, "weekly expiry changed heatmap or retained tokens", later.Stats)
}
