package tui

import (
	"encoding/json"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// todosRenderer is the generic extension view the todo panel draws. The key
// is chosen by the daemon's configuration and carries no meaning here.
const todosRenderer = "todos"

// maxTodosData bounds one extension payload before it is decoded.
const maxTodosData = 16 << 10

// todosFromExtensions returns the first valid "todos" view. ok is false when
// none is valid; an empty step list is a valid view that clears the plan.
func todosFromExtensions(views []proto.ExtensionView) (steps []view.PlanStep, ok bool) {
	for _, v := range views {
		if v.Renderer != todosRenderer || len(v.Data) > maxTodosData {
			continue
		}
		var data struct {
			Steps *[]view.PlanStep `json:"steps"`
		}
		if json.Unmarshal(v.Data, &data) != nil || data.Steps == nil {
			continue
		}
		if validTodos(*data.Steps) {
			return *data.Steps, true
		}
	}
	return nil, false
}

func validTodos(steps []view.PlanStep) bool {
	ids := make(map[string]bool, len(steps))
	for _, s := range steps {
		if s.ID == "" || s.Goal == "" || ids[s.ID] {
			return false
		}
		switch s.Status {
		case "pending", "in_progress", "completed":
		default:
			return false
		}
		ids[s.ID] = true
	}
	return true
}

// todoPlan is the plan this tab shows and whether it came from a generic
// "todos" view, which needs no legacy plugin placement. The decoded view is
// cached against the meta's extension slice, so each received meta is parsed
// once and a replaced or cleared meta is never served from a stale cache.
func (t *tab) todoPlan() ([]view.PlanStep, bool) {
	ext := t.snapshot.Meta.Extensions
	if len(ext) == 0 {
		return t.snapshot.Meta.Plan, false
	}
	if len(t.todoSrc) != len(ext) || &t.todoSrc[0] != &ext[0] {
		t.todoSrc = ext
		t.todoSteps, t.todoGeneric = todosFromExtensions(ext)
	}
	if t.todoGeneric {
		return t.todoSteps, true
	}
	return t.snapshot.Meta.Plan, false
}
