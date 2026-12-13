package render

import (
	"strings"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/extensionapi"
	"github.com/yaocccc/mogu/internal/tui/render/tooldetail"
	"github.com/yaocccc/mogu/internal/view"
)

// IsTool reports the two transcript roles that share tools' layout,
// expansion, history loading and inspector actions.
func IsTool(role string) bool { return role == "tool" || role == "toolResult" }

// ToolViews is an immutable, optional set of instance-bound presentation hooks.
// A nil provider preserves native tool rendering and generic fallback.
type ToolViews struct {
	Policy     func(string) extensionapi.CardPolicy
	Layout     func(extensionapi.CardHost, view.Item, config.Theme, extensionapi.CardOptions, int) ([]string, []extensionapi.Block, bool)
	Detail     func(extensionapi.CardHost, view.Item, config.Theme, int) ([]string, bool)
	FullDetail tooldetail.Provider
}

func cardHost() extensionapi.CardHost {
	return extensionapi.CardHost{Map: visualMap, String: visualString, Paint: paint, Clean: Clean, OneLine: oneLine, Fit: fit, Wrap: visualWrap,
		Badge: withToolBadge, Tokens: tokenBadge, Expanded: func(id string, o extensionapi.CardOptions) bool {
			return isExpanded(id, Options{ExpandTools: o.ExpandTools, Expanded: o.Expanded})
		}, Compact: compactBubble, Frame: frame}
}
func cardOptions(o Options) extensionapi.CardOptions {
	return extensionapi.CardOptions{ExpandTools: o.ExpandTools, Expanded: o.Expanded}
}
func extensionPolicy(name string, tools *ToolViews) extensionapi.CardPolicy {
	if tools != nil && tools.Policy != nil {
		return tools.Policy(name)
	}
	return extensionapi.CardPolicy{}
}
func toolLayout(item view.Item, theme config.Theme, opts Options, width int) ([]string, []Block) {
	// Summaries never supply enough data for a specialized renderer.
	if tools := opts.Tools; !item.ToolSummary && tools != nil && tools.Layout != nil {
		if rows, blocks, ok := tools.Layout(cardHost(), item, theme, cardOptions(opts), width); ok {
			return rows, blocks
		}
	}
	rows := toolBody(item, theme, opts, width)
	return rows, []Block{{ID: item.ID, Role: item.Role, MessageIndex: item.MessageIndex, End: len(rows), Foldable: true, Expanded: isExpanded(item.ID, opts)}}
}

// ToolResultRows is the unabridged, display-only inspector view. It deliberately
// bypasses transcript snippets, tail limits and single-line code truncation.
func ToolResultRows(item view.Item, theme config.Theme, width int, providers ...*ToolViews) []string {
	var provider tooldetail.Provider
	if tools := at(providers, 0); tools != nil {
		provider = tools.FullDetail
	}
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
	}, provider)
}

// ToolResultFrame uses the sidebar's square corners, padding and gradient.
// The caller supplies interior rows, including its title and status rows.
func ToolResultFrame(content []string, width int, theme config.Theme) []string {
	return sidebarBox(content, max(1, width), theme, false, nil)
}

func ToolResultTitle(item view.Item) string {
	path := visualString(visualMap(item.Arguments), "path")
	return strings.TrimSpace(oneLine(item.ToolName + " " + path))
}
