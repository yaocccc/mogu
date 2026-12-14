// Ported from pi-goui internal/extensions/toolrender/detail/worker_summary.go.

package detail

import (
	"cmp"
	"encoding/json"

	"github.com/yaocccc/mogu/internal/view"
)

// WorkerTaskResult resolves a stable task key against the latest saved snapshot.
func WorkerTaskResult(item view.Item, key string) (view.Item, string, bool) {
	if key != "" {
		for _, task := range WorkerTasks(item) {
			if task.Key == key {
				return task.Item, task.Title, true
			}
		}
	}
	return view.Item{}, "", false
}

// WorkerTaskSummary renders only the user-facing fields of one saved task.
// Do not fall back to dumping the batch, contracts, transport IDs or activity.
func (v *Renderer) WorkerTaskSummary(item view.Item, reason string) {
	v.Line(v.L("Brief details · full session record unavailable"), v.Theme.Warning)
	v.Line(reason, v.Theme.Muted)
	tasks, _ := decodeMap(item.Details)["tasks"].([]any)
	if len(tasks) != 1 {
		return
	}
	task, _ := tasks[0].(map[string]any)
	v.Line("", "")
	v.Field(task, "title", v.L("Task"))
	v.Field(task, "objective", v.L("Objective"))

	result, ok := task["result"].(map[string]any)
	if !ok {
		result = decodeMap([]byte(stringField(task, "result")))
	}
	if result != nil {
		task["result"] = result
	}
	status := cmp.Or(taskStatus(task), stringField(result, "status"))
	if status != "" {
		icon, color := WorkerStatusStyle(status, v.Theme)
		v.Line(v.L("Status")+"  "+icon+" "+StatusLabel(v.Theme, status), color)
	}
	preset := stringField(task, "requestedPreset", "preset")
	if resolved := stringField(task, "resolvedPreset"); resolved != "" && resolved != preset {
		if preset != "" {
			preset += " → "
		}
		preset += resolved
	}
	for _, field := range [][2]string{
		{"Mode", stringField(task, "mode")},
		{"Preset", preset},
		{"Phase", stringField(task, "phase")},
	} {
		if field[1] != "" {
			v.Line(v.L(field[0])+"  "+field[1], v.Theme.Muted)
		}
	}

	if result != nil {
		brief := make(map[string]any)
		for _, key := range []string{"summary", "validation", "acceptance", "changed_files", "findings", "risks", "error"} {
			if value, ok := result[key]; ok {
				brief[key] = value
			}
		}
		if len(brief) == 0 {
			return
		}
		task["result"] = brief
	} else if stringField(task, "result") == "" {
		return
	}
	v.Line("", "")
	v.workerResult(task)
}

// WorkerTaskIndex is the native index (details.tasks[].index) of the task
// with key in an authoritative Worker batch, or its position when the task
// has none; daemons address task recordings by it.
func WorkerTaskIndex(item view.Item, key string) (int, bool) {
	if key == "" || toolName(item.ToolName) != "worker" {
		return 0, false
	}
	s := ReadWorkerSnapshot(item)
	if !s.Authoritative {
		return 0, false
	}
	s.ResolveKeys()
	for _, slot := range s.Tasks {
		if slot.Key != key {
			continue
		}
		if n, ok := slot.Input["index"].(json.Number); ok {
			if v, err := n.Int64(); err == nil && v >= 0 {
				return int(v), true
			}
		}
		return slot.Position, true
	}
	return 0, false
}
