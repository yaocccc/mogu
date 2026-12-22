package render

import (
	"strings"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

// IsTool reports the two transcript roles that share tools' layout,
// expansion, history loading and inspector actions.
func IsTool(role string) bool { return role == "tool" || role == "toolResult" }

func toolLayout(item view.Item, theme config.Theme, opts Options, width int) ([]string, []Block) {
	if hasDisplayCard(item.Display) && IsTool(item.Role) {
		return displayCard(item, theme, opts, width)
	}
	rows := toolBody(item, theme, opts, width)
	return rows, []Block{{ID: item.ID, Role: item.Role, MessageIndex: item.MessageIndex, End: len(rows), Foldable: true, Expanded: isExpanded(item.ID, opts)}}
}

// ToolResultRows is the unabridged, display-only inspector view. It deliberately
// bypasses transcript snippets, tail limits and single-line code truncation.
func ToolResultRows(item view.Item, theme config.Theme, width int) []string {
	if item.Display != nil && !item.Display.GenericDetail && IsTool(item.Role) {
		return rawTool(item, theme, width)
	}
	return nativeToolRows(item, theme, width)
}

func ToolResultTitle(item view.Item) string {
	if item.Display != nil && IsTool(item.Role) {
		return oneLine(item.ToolName)
	}
	if toolShortName(item.ToolName) == "filechange" {
		return strings.TrimSpace(oneLine(item.ToolName + " " + toolPreview(item)))
	}
	path := toolStringField(decodeToolMap(item.Arguments), "path")
	return strings.TrimSpace(oneLine(item.ToolName + " " + path))
}
