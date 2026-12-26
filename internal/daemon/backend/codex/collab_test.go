//go:build unix

package codex

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

type workerSnapshot struct {
	Kind  string
	Tasks []struct {
		Index                                                     int
		TaskID, Title, Objective, Mode, ModelID, Thinking, Status string
		Result                                                    struct{ Summary []string }
	}
}

func TestCodexCollabWorkerDisplay(t *testing.T) {
	t.Parallel()
	s, err := native.NewScope(t.TempDir(), "")
	require.NoError(t, err)
	k, err := s.Key("thread")
	require.NoError(t, err)
	b := binding{src: driver.Source{Epoch: 1, Key: k}, active: "turn", events: make(chan driver.Event, 1), items: map[string]streamItem{}}
	send := func(method, item string) (driver.Event, workerSnapshot) {
		t.Helper()
		body := `{"threadId":"thread","turnId":"turn","item":` + item + `}`
		require.That(t, b.event(rpc.Event{Method: method, Params: json.RawMessage(body)}) && len(b.events) == 1, method)
		e := <-b.events
		require.That(t, e.Kind == driver.ToolUpdated && e.Display != nil && e.Display.ToolName == "worker" && e.Text == "", e)
		var snapshot workerSnapshot
		require.NoError(t, json.Unmarshal(e.Display.Details, &snapshot))
		require.That(t, snapshot.Kind == "worker-ui" && len(snapshot.Tasks) > 0, snapshot)
		return e, snapshot
	}
	const spawn = `{"id":"spawn","type":"collabAgentToolCall","tool":"spawnAgent","model":"gpt-x","reasoningEffort":"high","prompt":"private objective",`
	start, live := send("item/started", spawn+`"status":"inProgress"}`)
	require.That(t, !start.Display.Finished && live.Tasks[0].Status == "running", live)
	const ack = spawn + `"status":"completed","receiverThreadIds":["b"],"agentsStates":{"b":{"status":"running"}}}`
	done, snapshot := send("item/completed", ack)
	task := snapshot.Tasks[0]
	require.That(t, start.ItemID == done.ItemID && done.Display.Finished && !done.Display.Failed && task.Status == "unknown" && strings.Contains(task.Title, "running"), task)
	require.That(t, task.TaskID == "b" && task.Mode == "spawnAgent" && task.Objective == "private objective" && task.ModelID == "gpt-x" && task.Thinking == "high", task)

	const wait = `{"id":"wait","type":"collabAgentToolCall","tool":"wait","status":"completed","receiverThreadIds":["b","a","b"],"agentsStates":{"a":{"status":"errored","message":"problem"},"b":{"status":"completed","message":"result","internal":"not-for-display"},"c":{"status":"shutdown"}}}`
	result, snapshot := send("item/completed", wait)
	require.That(t, len(snapshot.Tasks) == 3 && !bytes.Contains(result.Display.Details, []byte("not-for-display")), snapshot)
	for i, state := range []string{"completed", "failed", "cancelled"} {
		v := snapshot.Tasks[i]
		require.That(t, v.Index == i && v.Status == state, v)
	}
	require.That(t, snapshot.Tasks[0].TaskID == "b" && strings.Join(snapshot.Tasks[0].Result.Summary, "") == "result" && strings.Join(snapshot.Tasks[1].Result.Summary, "") == "problem", snapshot)
	const failure = `{"id":"failed","type":"collabAgentToolCall","status":"failed","prompt":42,"agentsStates":[]}`
	failed, snapshot := send("item/completed", failure)
	require.That(t, failed.Display.Failed && snapshot.Tasks[0].Status == "failed", snapshot)

	const stale = `{"id":"stale","type":"collabAgentToolCall","status":"inProgress","agentsStates":{"x":{"status":"pendingInit"}}}`
	wire := `{"thread":{"id":"thread","sessionId":"s","cwd":"/work","turns":[{"id":"turn","status":"completed","items":[` + ack + "," + wait + "," + failure + "," + stale + `]}]}}`
	thread, err := native.DecodeRead(t.Context(), s, k, "/work", []byte(wire))
	require.NoError(t, err)
	p, err := thread.Project(driver.Span{})
	require.NoError(t, err)
	require.That(t, len(p.Items) == 4, p.Items)
	last := p.Items[3]
	var archived workerSnapshot
	require.NoError(t, json.Unmarshal(last.Details, &archived))
	require.That(t, !last.Running && !last.HasResult && len(archived.Tasks) == 1 && archived.Tasks[0].Status == "unknown", "stale call still active", last)
	for i, e := range []driver.Event{done, result, failed} {
		it, rec := p.Items[i], p.History.Records[i]
		require.That(t, it.Role == "tool" && it.ID == e.ItemID && it.ToolName == "worker" && it.ToolID == "" && !it.Running && it.HasResult && it.Error == e.Display.Failed, it)
		require.That(t, bytes.Equal(it.Details, e.Display.Details) && bytes.Equal(it.Arguments, e.Display.Arguments), it)
		require.That(t, rec.Role == "tool" && rec.Text == "" && it.Text == "", "collaboration leaked into handoff", rec)
	}
}
