// Package subsession reads and replays v1 recordings through the Pi extension bridge.
package subsession

import "encoding/json"

// Task is a child row resolved by a tool view declaration.
type Task struct {
	Index   int
	Active  bool
	ModelID string
	// Transcript is nil when the task saved no recording.
	Transcript *Transcript
	// Malformed reports a transcript field that is not a valid descriptor.
	Malformed bool
}

// RecordingTask validates a v1 descriptor from a declared row.
// Only the typed fields, never the raw ref, go to the bridge.
func RecordingTask(index int, model string, active bool, ref json.RawMessage) Task {
	task := Task{Index: index, ModelID: model, Active: active}
	if len(ref) > 0 && string(ref) != "null" {
		var tr Transcript
		if json.Unmarshal(ref, &tr) == nil && tr.Valid() {
			task.Transcript = &tr
		} else {
			task.Malformed = true
		}
	}
	return task
}
