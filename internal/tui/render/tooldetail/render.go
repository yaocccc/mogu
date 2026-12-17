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
	theme config.Theme
	width int
	hooks Hooks
	rows  []string
}

// Render returns unabridged result rows. Each call owns its mutable display data.
func Render(item view.Item, theme config.Theme, width int, hooks Hooks) []string {
	v := renderer{theme: theme, width: max(1, width), hooks: hooks}
	v.tool(item)
	return v.rows
}

func (v *renderer) tool(item view.Item) {
	name := toolName(item.ToolName)
	generic := item.Display != nil && item.Display.GenericDetail
	var args map[string]any
	if generic {
		// The projection explicitly requests native fields, even for a
		// name that would otherwise consume them in a specialized view.
		name = ""
	} else if name != "filechange" {
		args = decodeMap(item.Arguments)
	}
	// Decode once into call-local storage. Keep the original shape even
	// after tool-specific views consume their recognized fields.
	value, valid := decodeJSON(item.Details)
	details, object := value.(map[string]any)
	empty := valid && (value == nil || object && len(details) == 0)
	if !object {
		details = map[string]any{}
	}
	if name == "filechange" {
		v.fileChange(item, details)
	} else if item.Error {
		if generic {
			v.genericParameters(item.Arguments)
		}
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
			v.write(item, args)
		case "edit":
			v.edit(item, args, details)
		case "bash", "shell", "powershell":
			v.bash(item, args, details)
		case "codemode":
			v.codemode(item, args, details)
		default:
			v.generic(item, details, empty)
		}
	}
	if len(details) > 0 {
		v.heading(v.tr("Details", "详情"))
		v.value(details, "")
	} else if !object && len(item.Details) > 0 && string(item.Details) != "null" {
		v.heading(v.tr("Details", "详情"))
		if valid {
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
