package codex

import (
	"maps"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Codex rust-v0.177.1: core/src/tools/spec_plan.rs gates registration.
// shell_tool controls exec_command and write_stdin together; disabling
// unified_exec alone would still leave one-shot command execution.
var toolOverrides = map[string]struct {
	key   string
	value any
}{
	"web_search":         {"web_search", "disabled"},
	"update_plan":        {"tools.update_plan.enabled", false},
	"request_user_input": {"tools.experimental_request_user_input.enabled", false},
	"view_image":         {"features.view_image", false},
	"shell_tool":         {"features.shell_tool", false},
}

// ToolNames lists only the native switches supported by this adapter.
func ToolNames() []string { return slices.Sorted(maps.Keys(toolOverrides)) }

// Capabilities reports the instance ceiling for the native app server.
func Capabilities() driver.Capabilities {
	return driver.Capabilities{
		SetModel: true, SetThinking: true, Images: true, Steer: true,
		Approval: true, Fork: true, Compact: true,
	}
}
