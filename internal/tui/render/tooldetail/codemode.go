package tooldetail

import (
	"encoding/json"
	"fmt"

	"github.com/yaocccc/mogu/internal/tui/render/tooldata"
	"github.com/yaocccc/mogu/internal/view"
)

func (v *renderer) codemode(item view.Item, args, details map[string]any) {
	code := stringField(args, "code", "script")
	if code != "" {
		v.heading("› " + v.tr("Script", "脚本"))
		v.code(code, "", "javascript", 1)
	}
	v.parameters(args, code, "code", "script")
	output, state, seconds := tooldata.ScriptOutput(item.Text)
	switch {
	case item.Running:
		v.line(v.tr("⋯ Running script…", "⋯ 脚本运行中…"), v.theme.Warning)
	case state == "failed":
		v.line(v.tr("✗ Script failed", "✗ 脚本失败"), v.theme.Error)
	case state == "completed":
		v.line(v.tr("✓ Script completed", "✓ 脚本已完成"), v.theme.Success)
	case item.HasResult:
		v.line(v.tr("■ Script finished", "■ 脚本已结束"), v.theme.Muted)
	default:
		v.line(v.tr("○ Preparing script", "○ 正在准备脚本"), v.theme.Muted)
	}
	if seconds != "" {
		v.line(fmt.Sprintf(v.tr("Wall time · %s seconds", "耗时 · %s 秒"), seconds), v.theme.Muted)
	}
	v.calls(details)
	v.commandOutput(item, output)
}

func (v *renderer) calls(details map[string]any) {
	calls, ok := details["calls"].([]any)
	if !ok {
		return
	}
	v.heading(fmt.Sprintf(v.tr("Tool calls · %d", "工具调用 · %d"), len(calls)))
	for i, value := range calls {
		call, ok := value.(map[string]any)
		if !ok {
			v.value(value, "")
			continue
		}
		call = copyMap(call)
		title := fmt.Sprintf("#%d · %s", i+1, stringField(call, "name"))
		if _, ok := call["name"].(string); ok {
			delete(call, "name")
		}
		if status, ok := call["status"].(string); ok {
			icon, color := "○", v.theme.Muted
			switch status {
			case "ok", "completed":
				icon, color = "✓", v.theme.Success
			case "running":
				icon, color = "⋯", v.theme.Warning
			case "error", "failed":
				icon, color = "✗", v.theme.Error
			case "cancelled":
				icon = "⊘"
			}
			// The transcript's trace puts status and tool identity on one
			// compact line; keep the exact status instead of inferring it.
			v.line(title+" · "+icon+" "+status, color)
			delete(call, "status")
		} else {
			v.heading(title)
			v.field(call, "status", v.tr("Status", "状态"))
		}
		if duration, ok := call["durationMs"].(json.Number); ok {
			v.line("durationMs: "+duration.String()+" ms", v.theme.Muted)
			delete(call, "durationMs")
		}
		if cost, ok := call["cost"].(json.Number); ok {
			// Exact decimal cost, not a rounded transcript badge.
			v.line("cost: $"+cost.String(), v.theme.Muted)
			delete(call, "cost")
		}
		v.callValue(call, "args", v.tr("Arguments", "调用参数"))
		if failure, ok := call["error"].(string); ok {
			v.line(v.tr("Error", "错误"), v.theme.Error)
			v.line(failure, v.theme.Error)
			delete(call, "error")
		} else {
			v.field(call, "error", v.tr("Error", "错误"))
		}
		v.callValue(call, "result", v.tr("Result", "结果"))
		if len(call) > 0 {
			v.value(call, "")
		}
	}
	delete(details, "calls")
}

// Calls commonly encode their arguments as JSON strings. Show their structure
// without coercing ordinary text or scalar strings into different values.
func (v *renderer) callValue(call map[string]any, key, label string) {
	if text, ok := call[key].(string); ok {
		if decoded, valid := tooldata.NestedJSON(text); valid {
			call[key] = decoded
		}
	}
	v.field(call, key, label)
}
