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
func cardLayout(item view.Item, theme config.Theme, opts Options, width int) ([]string, []Block, bool) {
	if opts.Tools != nil && opts.Tools.Layout != nil {
		return opts.Tools.Layout(cardHost(), item, theme, cardOptions(opts), width)
	}
	return nil, nil, false
}
func toolLayout(item view.Item, theme config.Theme, opts Options, width int) ([]string, []Block) {
	if item.ToolSummary {
		// A summary is not valid input to Worker or other detail renderers.
		expanded := isExpanded(item.ID, opts)
		rows := []string{toolCallHeader(item, expanded, theme, width)}
		// Folded summaries show only the header; the second line carries load state when open.
		if preview := oneLine(item.Text); expanded && preview != "" {
			rows = append(rows, paint(fit("  "+preview, width), theme.Muted))
		}
		return rows, []Block{{ID: item.ID, Role: item.Role, MessageIndex: item.MessageIndex, End: len(rows), Foldable: true, Expanded: expanded}}
	}
	if rows, blocks, ok := cardLayout(item, theme, opts, width); ok {
		return rows, blocks
	}
	rows := toolBody(item, theme, opts, width)
	return rows, []Block{{ID: item.ID, Role: item.Role, MessageIndex: item.MessageIndex, Start: 0, End: len(rows), Foldable: true, Expanded: isExpanded(item.ID, opts)}}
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
			for _, line := range strings.Split(cleanCode(text), "\n") {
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
