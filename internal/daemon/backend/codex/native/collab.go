package native

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// CollabFields are optional display data. Decode them only on collaboration
// items: other variants may use the same field names with different shapes.
type CollabFields struct {
	ReceiverThreadIDs, AgentsStates json.RawMessage
	Prompt, Model, ReasoningEffort  json.RawMessage
}

type agentState struct{ Status, Message string }

func (a agentState) collabStatus(started bool, status string) string {
	switch a.Status {
	case "completed":
		return "completed"
	case "errored", "notFound":
		return "failed"
	case "interrupted", "shutdown":
		return "cancelled"
	}
	switch status {
	case "failed":
		return "failed"
	case "interrupted":
		return "cancelled"
	}
	if !started {
		return "unknown"
	}
	if a.Status == "pendingInit" {
		return "queued"
	}
	return "running"
}

func collabText(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return strings.TrimSpace(s)
}

// CollabDisplay projects a point-in-time tool call, not a subscription to the
// child thread. Only a live start can spin. A successful spawn/wait does not
// establish that any child finished; preserve its last known state in the title.
func (c CollabFields) CollabDisplay(tool, status string, started bool) *driver.DisplayUpdate {
	var receivers []string
	var states map[string]agentState
	_ = json.Unmarshal(c.ReceiverThreadIDs, &receivers)
	_ = json.Unmarshal(c.AgentsStates, &states)
	var ids []string
	seen := map[string]bool{}
	for _, id := range append(receivers, slices.Sorted(maps.Keys(states))...) {
		if ValidToken(id) && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
			if len(ids) == 64 { // bound per-receiver expansion of untrusted data
				break
			}
		}
	}
	if len(ids) == 0 {
		ids = append(ids, "") // spawn has no receiver until acknowledged
	}
	if !ValidToken(tool) {
		tool = "subagent"
	}
	failed := status == "failed" || status == "interrupted"
	prompt, model, effort := collabText(c.Prompt), collabText(c.Model), collabText(c.ReasoningEffort)
	// Bound repeated prompt and result text across the whole snapshot.
	clip := func(s string, limit int) string {
		if len(s) <= limit {
			return s
		}
		return strings.ToValidUTF8(s[:limit], "") + "…"
	}
	tasks := make([]map[string]any, 0, len(ids))
	for i, id := range ids {
		a := states[id]
		title, state := tool, a.collabStatus(started, status)
		if !started && (a.Status == "running" || a.Status == "pendingInit") {
			title += " · " + a.Status
		}
		label := cmp.Or(prompt, id)
		if len(ids) > 1 {
			label = id
		}
		if label != "" {
			title += " · " + clip(label, 120)
		}
		task := map[string]any{"index": i, "taskId": id, "mode": tool, "title": title, "status": state,
			"objective": clip(prompt, (64<<10)/len(ids)), "modelId": clip(model, 256), "thinking": clip(effort, 64)}
		if a.Message != "" {
			task["result"] = map[string]any{"summary": []string{clip(a.Message, (128<<10)/len(ids))}}
		}
		tasks = append(tasks, task)
	}
	// Lazy history previews use the argument title until details are loaded.
	args, _ := json.Marshal(map[string]string{"title": tool})
	details, _ := json.Marshal(map[string]any{"kind": "worker-ui", "tasks": tasks})
	return &driver.DisplayUpdate{ToolName: "worker", DisplayOnly: true, Arguments: args, Details: details, Finished: !started, Failed: failed}
}
