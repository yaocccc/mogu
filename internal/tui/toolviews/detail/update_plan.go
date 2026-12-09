// Ported from pi-goui internal/extensions/toolrender/detail/update_plan.go.

package detail

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/yaocccc/mogu/internal/view"
)

// updatePlan uses the recorded plan, never promotes an argument preview to a result.
func (v *Renderer) UpdatePlan(item view.Item, args, details map[string]any) {
	plan, recorded := details["plan"]
	if !recorded {
		plan = args["steps"]
	}
	if recorded {
		v.Heading(v.L("Plan"))
	} else {
		v.Heading(v.L("Plan preview · not recorded"))
	}
	if steps, ok := plan.([]any); ok {
		for i, value := range steps {
			step, ok := value.(map[string]any)
			if !ok {
				v.Value(value, "")
				continue
			}
			rest := copyMap(step)
			status, _ := step["status"].(string)
			marker, color := "?", v.Theme.Muted
			switch status {
			case "completed":
				marker, color = "✓", v.Theme.Success
			case "in_progress":
				marker, color = "●", v.Theme.Warning
			case "pending":
				marker = "○"
			}
			v.Line(fmt.Sprintf("%s %d · %s", marker, i+1, StatusLabel(v.Theme, status)), color)
			if _, ok := step["status"].(string); ok {
				delete(rest, "status")
			}
			if goal, ok := step["goal"].(string); ok {
				v.Line(goal, v.Theme.Text)
				delete(rest, "goal")
			}
			if id, ok := step["id"].(string); ok {
				v.Line("id · "+id, v.Theme.Muted)
				delete(rest, "id")
			}
			if len(rest) > 0 {
				v.Value(rest, "")
			}
		}
		if len(steps) == 0 {
			v.Line(v.L("(empty plan)"), v.Theme.Muted)
		}
	} else if recorded || plan != nil {
		v.Value(plan, "")
	}
	if recorded {
		delete(details, "plan")
	}
	params := copyMap(args)
	if reflect.DeepEqual(args["steps"], plan) {
		delete(params, "steps")
	}
	if progress, ok := params["progress"]; ok {
		v.Heading(v.L("Progress evidence · submitted"))
		v.Value(progress, "")
		delete(params, "progress")
	}
	if len(params) > 0 {
		v.Heading(v.L("Parameters"))
		v.Value(params, "")
	}
	activeSnapshot := details["task_status"] == "active"
	v.Field(details, "task_status", v.L("Task status"))
	v.Field(details, "boundary", v.L("Completion boundary"))
	v.Field(details, "completed_step_ids", v.L("Completed step IDs"))
	v.Field(details, "progress_recorded", v.L("Progress recorded"))
	// Only remove the exact machine snapshot already represented above. Advice
	// after it, unfamiliar envelopes and extra snapshot fields stay visible.
	text := item.Text
	const prefix = `<sol-pi-plan task_status="active">`
	const suffix = "</sol-pi-plan>"
	if recorded && activeSnapshot && strings.HasPrefix(text, prefix) {
		if end := strings.Index(text, suffix); end >= len(prefix) {
			snapshot := decodeMap([]byte(text[len(prefix):end]))
			if len(snapshot) == 1 && reflect.DeepEqual(snapshot["steps"], plan) {
				text = strings.TrimPrefix(text[end+len(suffix):], "\n")
			}
		}
	}
	v.Output(text)
}
