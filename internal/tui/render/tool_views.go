package render

import (
	"strings"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render/tooldetail"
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
		return RawTool(item, theme, width)
	}
	return nativeToolRows(item, theme, width)
}

func nativeToolRows(item view.Item, theme config.Theme, width int) []string {
	return tooldetail.Render(item, theme, width, tooldetail.Hooks{
		Line: func(text, color string, width int) []string {
			var rows []string
			// Style source lines separately: multiline styling pads short rows.
			for line := range strings.SplitSeq(cleanCode(text), "\n") {
				rows = append(rows, visualWrap(paint(line, color), width)...)
			}
			return rows
		},
		Clean: Clean, CodeRows: codeRows, DiffRows: diffRows, DiffCounts: diffCounts,
	})
}

func ToolResultTitle(item view.Item) string {
	if item.Display != nil && IsTool(item.Role) {
		return oneLine(item.ToolName)
	}
	if visualName(item.ToolName) == "filechange" {
		return strings.TrimSpace(oneLine(item.ToolName + " " + toolPreview(item)))
	}
	path := visualString(visualMap(item.Arguments), "path")
	return strings.TrimSpace(oneLine(item.ToolName + " " + path))
}
