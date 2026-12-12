// Ported from pi-goui internal/extensions/toolrender/detail/worker_summary.go.

package detail

import (
	"encoding/json"

	"github.com/yaocccc/mogu/internal/tui/config"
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

func selectedFields(source map[string]json.RawMessage, keys ...string) map[string]json.RawMessage {
	fields := map[string]json.RawMessage{}
	for _, key := range keys {
		if raw, ok := source[key]; ok {
			fields[key] = raw
		}
	}
	return fields
}

// WorkerTaskSummaryRows renders an already-isolated task snapshot. The allowlist
// deliberately excludes transport IDs, contracts, raw payloads and activity logs;
// this is a clearly labelled fallback, not a reconstructed conversation.
func WorkerTaskSummaryRows(item view.Item, reason string, theme config.Theme, width int, line func(string, string, int) []string, clean func(string) string, renderResult func(view.Item, config.Theme, int) []string) []string {
	var data struct{ Tasks []map[string]json.RawMessage }
	_ = json.Unmarshal(item.Details, &data)
	selected := map[string]json.RawMessage{}
	if len(data.Tasks) == 1 {
		task := data.Tasks[0]
		selected = selectedFields(task, "title", "objective", "status", "mode", "requestedPreset", "resolvedPreset", "phase")
		if _, ok := selected["requestedPreset"]; !ok {
			if raw, ok := task["preset"]; ok {
				selected["requestedPreset"] = raw
			}
		}
		var result map[string]json.RawMessage
		raw := task["result"]
		var text string
		encoded := json.Unmarshal(raw, &text) == nil
		if encoded {
			raw = json.RawMessage(text)
		}
		if json.Unmarshal(raw, &result) == nil && result != nil {
			brief := selectedFields(result, "status", "summary", "validation", "acceptance", "changed_files", "findings", "risks", "error")
			selected["result"], _ = json.Marshal(brief)
		} else if encoded {
			selected["result"] = task["result"]
		}
	}
	brief := item
	brief.Arguments, brief.Text, brief.Images = nil, "", nil
	brief.Details, _ = json.Marshal(map[string]any{"tasks": []any{selected}})
	rows := line(Label(theme, "Brief details · full session record unavailable"), theme.Muted, max(1, width))
	rows = append(rows, line(clean(reason), theme.Muted, max(1, width))...)
	return append(rows, renderResult(brief, theme, width)...)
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
