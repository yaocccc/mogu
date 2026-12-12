package tooldetail

import (
	"encoding/json"
	"strings"

	"github.com/yaocccc/mogu/internal/view"
)

// Keep the command first, like the transcript's terminal card. The inspector
// adds a compact execution footer, but never applies the card's output limit.
func (v *renderer) bash(item view.Item, args, details map[string]any) {
	command := v.commandInvocation(item, args)
	if command {
		switch {
		case item.Running:
			v.line(v.tr("⋯ Running…", "⋯ 运行中…"), v.theme.Warning)
		case item.HasResult:
			// A completed tool call does not by itself prove a zero exit code.
			v.line(v.tr("■ Finished", "■ 已结束"), v.theme.Muted)
		default:
			v.line(v.tr("○ Preparing command", "○ 正在准备命令"), v.theme.Muted)
		}
	}
	v.commandExit(details)
	if command || item.Text != "" {
		v.commandOutput(item, item.Text)
	}
}

// The shared dispatcher prints failure text first; retain the invocation and
// metadata without introducing a second, apparently successful result section.
func (v *renderer) failedCommand(item view.Item, args, details map[string]any) {
	v.commandInvocation(item, args)
	v.commandExit(details)
}

func (v *renderer) commandInvocation(item view.Item, args map[string]any) bool {
	command := stringField(args, "command", "cmd", "script")
	language, prompt := "bash", "$"
	if toolName(item.ToolName) == "powershell" {
		language, prompt = "powershell", "PS>"
	}
	if command != "" {
		v.line(prompt+" "+v.tr("Command", "命令"), v.theme.Accent)
		v.code(command, "", language, 1)
	}
	// Transcript cards include timeout/cwd beside the command. Put them below
	// it here so arbitrarily long or nested parameters remain fully readable.
	v.parameters(args, command, "command", "cmd", "script")
	return command != ""
}

func (v *renderer) commandExit(details map[string]any) {
	value, ok := details["exitCode"]
	if !ok {
		return
	}
	color, mark := v.theme.Muted, "○"
	if number, ok := value.(json.Number); ok {
		if n, err := number.Int64(); err == nil {
			color, mark = v.theme.Success, "✓"
			if n != 0 {
				color, mark = v.theme.Error, "✗"
			}
		}
	}
	switch value.(type) {
	case map[string]any, []any:
		v.heading(v.tr("Exit code", "退出码"))
		v.value(value, "")
	default:
		// Exact values, including nonstandard values, remain available; no
		// floating-point conversion or guessing success from a string value.
		v.line(strings.Join([]string{mark, v.tr("Exit code", "退出码") + " ·", v.scalar(value)}, " "), color)
	}
	delete(details, "exitCode")
}
