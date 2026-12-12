// Ported from pi-goui internal/extensions/toolrender/cards/dispatch.go.
// Ported from pi-goui internal/extensions/toolrender/cards/host.go.
//
// Package cards owns third-party compact tool layouts, never execution state.
package cards

import (
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/extensionapi"
	"github.com/yaocccc/mogu/internal/tui/render/tooldata"
	"github.com/yaocccc/mogu/internal/view"
)

type Renderer struct{ extensionapi.CardHost }

func New(host extensionapi.CardHost) *Renderer { return &Renderer{host} }

type Options = extensionapi.CardOptions
type Block = extensionapi.Block

// tr selects Mogu-owned card copy for the theme's language. Tool data shown
// in a card (titles, answers, summaries, output) is never translated.
func tr(theme config.Theme, en, zh string) string { return theme.Language.Text(en, zh) }

// Policy owns extension-specific presentation decisions. Unknown tools retain
// the host's generic fallback; native tools and codemode are not claimed here.
func Policy(name string) extensionapi.CardPolicy {
	switch tooldata.ToolName(name) {
	case "worker":
		return extensionapi.CardPolicy{Specialized: true, DefaultExpanded: true}
	case "ask_question":
		return extensionapi.CardPolicy{Specialized: true, Compact: true}
	default:
		return extensionapi.CardPolicy{}
	}
}

// Layout optionally supplies a complete card, including its child hit regions.
func (r *Renderer) Layout(item view.Item, theme config.Theme, opts Options, width int) ([]string, []Block, bool) {
	if tooldata.ToolName(item.ToolName) != "worker" {
		return nil, nil, false
	}
	rows, blocks := r.WorkerLayout(item, theme, opts, width)
	return rows, blocks, true
}

// Detail supplies compact transcript content, not the full inspector document.
func (r *Renderer) Detail(item view.Item, theme config.Theme, width int) ([]string, bool) {
	switch tooldata.ToolName(item.ToolName) {
	case "worker":
		rows, _ := r.WorkerDetailRows(item, theme, Options{ExpandTools: true}, width)
		return rows, true
	case "ask_question":
		return r.QuestionRows(item, theme, width), true
	default:
		return nil, false
	}
}
