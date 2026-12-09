package worker

import "encoding/json"

// Task is the part of a Worker task (details.tasks[] of a kind=worker-ui
// tool item) that addresses its recording.
type Task struct {
	Index   int
	Status  string
	ModelID string
	// Transcript is nil when the task saved no recording.
	Transcript *Transcript
	// Malformed reports a transcript field that is not a valid descriptor.
	Malformed bool
}

// Tasks lists the tasks of a Worker tool item's details; nil for other data.
func Tasks(tool string, details json.RawMessage) []Task {
	if tool != "worker" || len(details) == 0 {
		return nil
	}
	var d struct {
		Kind  string
		Tasks []struct {
			Index           *int
			Status, ModelID string
			Transcript      json.RawMessage
		}
	}
	if json.Unmarshal(details, &d) != nil || d.Kind != "worker-ui" {
		return nil
	}
	out := make([]Task, 0, len(d.Tasks))
	for i, t := range d.Tasks {
		task := Task{Index: i, Status: t.Status, ModelID: t.ModelID}
		if t.Index != nil {
			task.Index = *t.Index
		}
		if len(t.Transcript) > 0 && string(t.Transcript) != "null" {
			var tr Transcript
			if json.Unmarshal(t.Transcript, &tr) == nil && tr.Valid() {
				task.Transcript = &tr
			} else {
				task.Malformed = true
			}
		}
		out = append(out, task)
	}
	return out
}

// Active reports a task status that may still produce records.
func Active(status string) bool {
	return status == "queued" || status == "running" || status == "cancelling" || status == "retrying"
}
