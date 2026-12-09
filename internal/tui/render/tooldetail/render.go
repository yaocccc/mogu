// Package tooldetail renders complete tool results independently of transcript cards.
package tooldetail

import (
	"fmt"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/extensionapi"
	"github.com/yaocccc/mogu/internal/view"
)

// Hooks supplies terminal rendering primitives from the parent render package.
// All hooks are required, pure, and must preserve content at the requested width.
// Line sanitizes and styles each source line separately (no multiline padding).
type Hooks = extensionapi.DetailHooks

type renderer struct {
	provider Provider
	theme    config.Theme
	width    int
	hooks    Hooks
	rows     []string
}

// Render returns unabridged result rows. Each call owns its mutable display data.
func Render(item view.Item, theme config.Theme, width int, hooks Hooks, providers ...Provider) []string {
	v := renderer{theme: theme, width: max(1, width), hooks: hooks}
	if len(providers) > 0 {
		v.provider = providers[0]
	}
	v.tool(item)
	return v.rows
}

func (v *renderer) tool(item view.Item) {
	args := decodeMap(item.Arguments)
	details := copyMap(decodeMap(item.Details))
	name := toolName(item.ToolName)
	if item.Error {
		v.line(v.tr("Tool failed", "工具失败"), v.theme.Error)
		v.line(item.Text, v.theme.Error)
		if name == "bash" || name == "shell" || name == "powershell" {
			v.failedCommand(item, args, details)
		}
	} else {
		switch name {
		case "read":
			v.read(item, args, details)
		case "write":
			v.write(item, args, details)
		case "edit":
			v.edit(item, args, details)
		case "bash", "shell", "powershell":
			v.bash(item, args, details)
		case "codemode":
			v.codemode(item, args, details)
		default:
			if !v.extensionResult(name, item, args, details) {
				v.generic(item, args, details)
			}
		}
	}
	if len(details) > 0 {
		v.heading(v.tr("Details", "详情"))
		v.value(details, "")
	} else if len(item.Details) > 0 && decodeMap(item.Details) == nil && string(item.Details) != "null" {
		v.heading(v.tr("Details", "详情"))
		if value, ok := decodeJSON(item.Details); ok {
			v.value(value, "")
		} else {
			v.line(string(item.Details), v.theme.Text)
		}
	}
	for i := range item.Images {
		v.line(fmt.Sprintf(v.tr("[image attachment %d · open from transcript]", "[图片附件 %d · 请在对话中打开]"), i+1), v.theme.Muted)
	}
	if len(v.rows) == 0 {
		v.line(v.tr("(waiting for result)", "（等待结果）"), v.theme.Muted)
	}
}
