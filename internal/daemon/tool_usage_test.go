package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/require"
)

func usageTemplate(t *testing.T, name string) *toolview.Template {
	t.Helper()
	raw := fmt.Sprintf(`{"driver":["pi"],"tool":%q,
		"each":"details.jobs","index":".id","batch":"details.group",
		"live":{"input":".context","output":".produced","turns":".round"},
		"final":{"when":{"path":".done","eq":true},"usage":".stats","at":".ended","model":".engine"}}`, name)
	tpl, err := toolview.CompileUsage("accounting", []byte(raw))
	require.NoError(t, err)
	return tpl
}

// Only native replay fixtures use raw messages. Drivers supply named details.
func (u *toolUsage) Apply(raw json.RawMessage, callID string) {
	var m struct {
		ToolName, ToolCallID string
		Details              json.RawMessage
	}
	if json.Unmarshal(raw, &m) == nil {
		u.ApplyToolDetails(m.ToolName, cmp.Or(m.ToolCallID, callID), m.Details)
	}
}

func TestToolUsageLiveActorAndReplay(t *testing.T) {
	t.Parallel()
	apply := checkToolUsageActorAndReplay(t)
	apply(`{"type":"agent_start"}`, 0, 0)
	const update = `{"type":"tool_execution_update","toolName":"run","toolCallId":"first","partialResult":{"details":{"group":"g","jobs":[`
	apply(update+`{"id":1,"context":100,"produced":5,"round":1}]}}}`, 100, 5)
	apply(update+`{"id":1,"context":40,"produced":7,"round":2}]}}}`, 40, 7)
	apply(update+`{"id":1,"context":100,"produced":999,"round":1}]}}}`, 40, 7)
	apply(`{"type":"tool_execution_end","toolName":"run","toolCallId":"continue","result":{"details":{"group":"g","jobs":[{"id":1,"context":40,"produced":3,"round":2}]}}}`, 40, 7)
	apply(`{"type":"message_end","message":{"role":"toolResult","toolName":"run","toolCallId":"continue","details":{"group":"g","jobs":[{"id":1,"produced":11,"round":3}]}}}`, 0, 11)
	// Same batch and index in a different tool do not collide. Without a
	// batch, the inner call ID must agree with the later toolResult.
	apply(`{"type":"tool_execution_end","toolName":"other","toolCallId":"outer","result":{"toolCallId":"g","details":{"jobs":[{"id":1,"produced":8,"context":9}]}}}`, 9, 19)
	apply(`{"type":"message_end","message":{"role":"toolResult","toolName":"other","toolCallId":"g","details":{"jobs":[{"id":1,"produced":8,"context":9}]}}}`, 9, 19)
	apply(`{"type":"agent_settled"}`, 9, 19)
	apply(`{"type":"agent_start"}`, 0, 0)
}

func TestToolUsageOmittedNames(t *testing.T) {
	t.Parallel()
	apply := checkToolUsageActorAndReplay(t)
	// The resolved name selects the declaration; a familiar payload is not enough.
	const details = `"details":{"kind":"worker-ui","tasks":[{"index":1,"usage":{"lastInput":70,"output":90}}],"jobs":[{"id":1,"context":7,"produced":9}]}`
	apply(`{"type":"agent_start"}`, 0, 0)
	apply(`{"type":"tool_execution_start","toolCallId":"a","toolName":"run"}`, 0, 0)
	apply(`{"type":"tool_execution_update","toolCallId":"a","partialResult":{`+details+`}}`, 7, 9)
	apply(`{"type":"tool_execution_end","toolCallId":"a","result":{`+details+`}}`, 7, 9)
	apply(`{"type":"message_end","message":{"role":"toolResult","toolCallId":"a",`+details+`}}`, 7, 9)
	// A named update can be the first observation, even without details.
	apply(`{"type":"tool_execution_update","toolCallId":"b","toolName":"other","partialResult":{}}`, 7, 9)
	apply(`{"type":"tool_execution_end","toolCallId":"b","result":{"toolCallId":"inner",`+details+`}}`, 14, 18)
	apply(`{"type":"message_end","message":{"role":"toolResult","toolCallId":"inner",`+details+`}}`, 14, 18)
	apply(`{"type":"message_end","message":{"role":"toolResult","toolCallId":"c","toolName":"run",`+details+`}}`, 21, 27)
	apply(`{"type":"tool_execution_end","toolCallId":"c","result":{`+details+`}}`, 21, 27)
	apply(`{"type":"message_start","message":{"role":"toolResult","toolCallId":"d","toolName":"run"}}`, 21, 27)
	apply(`{"type":"message_end","message":{"role":"toolResult","toolCallId":"d",`+details+`}}`, 28, 36)
	apply(`{"type":"agent_settled"}`, 28, 36)
	apply(`{"type":"agent_start"}`, 0, 0)
	apply(`{"type":"tool_execution_end","toolCallId":"a","result":{`+details+`}}`, 0, 0)
}

func TestToolUsageFiniteTotals(t *testing.T) {
	t.Parallel()
	apply := checkToolUsageActorAndReplay(t)
	apply(`{"type":"agent_start"}`, 0, 0)
	apply(`{"type":"tool_execution_end","toolCallId":"a","toolName":"run","result":{"details":{"jobs":[{"id":1,"context":1e308,"produced":1e308},{"id":2,"context":1e308,"produced":1e308},{"id":3,"context":7,"produced":9}]}}}`, 7, 9)
	apply(`{"type":"tool_execution_end","toolCallId":"b","toolName":"worker","result":{"details":{"kind":"worker-ui","tasks":[{"index":1,"usage":{"lastInput":1e308,"output":1e308}},{"index":2,"usage":{"lastInput":1e308,"output":1e308}}]}}}`, 7, 9)
}

func TestToolUsageFactoryPinsNativeKindAtRunStart(t *testing.T) {
	t.Parallel()
	var b pluginBridge
	start := b.newToolUsage("pi")
	alt, err := toolview.CompileUsage("accounting", []byte(`{"driver":["codex"],"tool":"run",
		"each":"details.jobs","index":".id",
		"live":{"input":".otherInput","output":".otherOutput","turns":".round"}}`))
	require.NoError(t, err)
	b.views.Store(toolview.New(usageTemplate(t, "run"), alt))
	run := start()
	other := b.newToolUsage("codex")()
	missing := b.newToolUsage("")()
	b.views.Store(toolview.New())
	details := json.RawMessage(`{"jobs":[{"id":1,"context":7,"produced":9,"otherInput":4,"otherOutput":8,"round":1}]}`)
	run.ApplyToolDetails("run", "call", details)
	in, out := run.Totals()
	require.That(t, in == 7 && out == 9, "run did not pin the registry at start")
	other.ApplyToolDetails("run", "call", details)
	in, out = other.Totals()
	require.That(t, in == 4 && out == 8, "different native owner used the wrong declaration")
	for _, observer := range []driver.ToolUsageObserver{missing, start()} {
		observer.ApplyToolDetails("run", "call", details)
		in, out := observer.Totals()
		require.That(t, in == 0 && out == 0, "usage leaked across owners or registry generations")
	}
}

func TestToolUsageRequiresDeclaration(t *testing.T) {
	t.Parallel()
	const details = `{"kind":"worker-ui","tasks":[{"index":0,"status":"completed","usage":{"turns":1,"output":7,"lastInput":2}}]}`
	viewOnly, err := toolview.Compile("custom", []byte(`{"driver":["pi"],"tool":"worker","card":{"title":"Custom"}}`))
	require.NoError(t, err)
	for _, views := range []*toolview.Registry{nil, (&Server{}).plugins.toolViews(), toolview.New(usageTemplate(t, "run")), toolview.New(viewOnly)} {
		observer := newToolUsage(views, "pi")
		observer.Apply(json.RawMessage(`{"role":"toolResult","toolName":"worker","toolCallId":"call","details":`+details+`}`), "")
		in, out := observer.Totals()
		activity := activityReader(views, "pi")("worker", "call", json.RawMessage(details))
		require.That(t, in == 0 && out == 0 && len(activity) == 0, "undeclared usage was counted")
	}
	base := usageTemplate(t, "run")
	require.That(t, toolview.New(viewOnly).UsageRevision("pi") == toolview.New().UsageRevision("pi"))
	require.That(t, toolview.New(viewOnly, base).UsageRevision("pi") == toolview.New(base).UsageRevision("pi"))
}

func TestToolUsageFinalTime(t *testing.T) {
	t.Parallel()
	read := activityReader(toolview.New(usageTemplate(t, "run")), "pi")
	const jobs = `"jobs":[{"id":2,"done":true,"stats":{"turns":3,"input":17}}]`
	final := read("run", "call", json.RawMessage(`{`+jobs+`}`))
	require.That(t, len(final) == 1 && final[0].ID == "call:2" && final[0].At.IsZero(), "a standalone call must inherit its entry time")
	final = read("run", "call", json.RawMessage(`{"group":"batch",`+jobs+`}`))
	require.That(t, len(final) == 0, "a resumable batch must have a stable completion time")
	final = read("run", "call", json.RawMessage(`{"group":"batch","jobs":[{"id":2,"done":true,"ended":1720000000123,"stats":{"turns":3}}]}`))
	require.That(t, len(final) == 1 && final[0].ID == "batch:2" && final[0].At.UnixMilli() == 1720000000123, final)
	final = read("run", "call", json.RawMessage(`{"group":"batch","jobs":[{"id":2,"done":true,"ended":9223372036854775807,"stats":{"turns":1}}]}`))
	require.That(t, len(final) == 0, "out-of-range timestamp cannot be encoded as JSON time")
}

func TestDashboardToolUsageReplaysUnchangedHistory(t *testing.T) {
	t.Parallel()
	root, state := t.TempDir(), t.TempDir()
	dir := filepath.Join(root, "sessions", "project")
	require.NoError(t, os.MkdirAll(dir, 0700))
	now := time.Now()
	record := func(name, call string) string {
		return fmt.Sprintf(`{"type":"message","id":%q,"timestamp":%q,"message":{"role":"toolResult","toolName":%q,"toolCallId":%q,"details":{"group":"g","jobs":[{"id":0,"done":true,"ended":%d,"engine":"vendor/child","stats":{"input":10,"output":2,"turns":3}},{"id":1,"done":false,"stats":{"input":100}},{"id":2,"done":true,"stats":{"turns":40}}]}}}`+"\n", call, now.Format(time.RFC3339), name, call, now.UnixMilli())
	}
	body := `{"type":"session","id":"parent","cwd":"/project"}` + "\n" + record("run", "a") + record("run", "again") + record("other", "b")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "parent.jsonl"), []byte(body), 0600))
	s := &Server{}
	s.plugins.manager = plugin.New(state, nil)
	defer s.plugins.manager.Close()
	d := &dashboardFeed{s: s, wake: make(chan struct{}, 1), path: filepath.Join(state, "activity.json"), sources: []session.DashboardSource{dashboardTestSource(root, "store.ledger")}}
	scan := func(count int) {
		t.Helper()
		require.That(t, d.due(now) == 0, "registry change did not invalidate the scan interval")
		d.scan(context.Background(), now)
		require.That(t, d.fresh && !d.failed && d.due(now) > 0, "dashboard scan failed")
		stats := d.window.Stats
		require.Thatf(t, stats.TodayTurns == count*3 && stats.Input == int64(count*10) && stats.Output == int64(count*2), "activity: %+v", stats)
		if count > 0 {
			require.That(t, len(stats.Models) == 1 && stats.Models[0].Name == "child", stats.Models)
		}
	}
	scan(0)
	run, other := usageTemplate(t, "run"), usageTemplate(t, "other")
	s.plugins.views.Store(toolview.New(run))
	d.refreshPluginCards()
	require.That(t, len(d.wake) == 1, "tool view change must wake the feed")
	scan(1)
	s.plugins.views.Store(toolview.New(run, other))
	scan(2)
	// A later replay must not charge events already recorded in the ledger.
	s.plugins.views.Store(nil)
	scan(2)
}
