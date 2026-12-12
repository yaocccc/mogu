package render

import (
	"maps"
	"strings"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

// Only the latest tool run can have an activity card. Assistant prose, a new
// user message or a system boundary ends it; thinking alone does not.
func toolActivityGroup(visible []view.Item, opts Options) string {
	if !opts.ShowToolActivity {
		return ""
	}
	end := len(visible) - 1
	for end >= 0 {
		item := visible[end]
		if item.Role == "thinking" || (item.Role == "assistant" && strings.TrimSpace(item.Text) == "" && !item.Error) {
			end--
			continue
		}
		if !IsTool(item.Role) {
			return ""
		}
		start := end
		for start > 0 && IsTool(visible[start-1].Role) {
			start--
		}
		return "tool-group:" + visible[start].ID
	}
	return ""
}

func toolActivityDefaultExpanded(item view.Item, tools ...*ToolViews) bool {
	if item.ToolSummary {
		return false // activity alone must never request details
	}
	switch visualName(item.ToolName) {
	case "write", "edit":
		return true
	default:
		return extensionPolicy(item.ToolName, at(tools, 0)).DefaultExpanded
	}
}

func toolActivityLayout(items []view.Item, theme config.Theme, opts Options, width int) ([]string, []Block) {
	return toolRun(items, theme, opts, width, true, false)
}

// Full groups and the three-call activity preview share child layout.
// Explicit folds always win, including in a live group.
func toolRun(items []view.Item, theme config.Theme, opts Options, width int, active, expanded bool) ([]string, []Block) {
	indent := min(2, max(0, width-1))
	prefix := strings.Repeat(" ", indent)
	var rows []string
	var blocks []Block
	if !expanded && len(items) > 3 {
		rows = append(rows, prefix+paint("…", theme.Muted))
		items = items[len(items)-3:]
	}
	for i, it := range items {
		child := opts
		if !expanded {
			child.ExpandTools = toolActivityDefaultExpanded(it, opts.Tools)
		} else if _, explicit := opts.Expanded[it.ID]; active && toolActivityDefaultExpanded(it, opts.Tools) && !explicit {
			child.Expanded = make(map[string]bool, len(opts.Expanded)+1)
			maps.Copy(child.Expanded, opts.Expanded)
			child.Expanded[it.ID] = i >= len(items)-3
		}
		lines, children := toolLayout(it, theme, child, max(1, width-indent))
		blocks = appendBlocks(blocks, children, len(rows))
		for _, line := range lines {
			rows = append(rows, prefix+line)
		}
	}
	return rows, blocks
}
