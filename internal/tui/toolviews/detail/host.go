// Ported from pi-goui internal/extensions/toolrender/detail/host.go.
//
// Package detail contains optional third-party full tool-result views.
package detail

import (
	"github.com/yaocccc/mogu/internal/tui/extensionapi"
	"github.com/yaocccc/mogu/internal/tui/render/tooldata"
	"github.com/yaocccc/mogu/internal/view"
)

type Renderer struct{ extensionapi.DetailHost }

var detailViews = map[string]func(*Renderer, view.Item, map[string]any, map[string]any){
	"worker":             (*Renderer).Worker,
	"ask_question":       (*Renderer).AskQuestion,
	"web_search":         (*Renderer).WebSearch,
	"fetch_content":      (*Renderer).FetchContent,
	"source_check":       (*Renderer).SourceCheck,
	"get_search_content": (*Renderer).GetSearchContent,
	"update_plan":        (*Renderer).UpdatePlan,
	"web_enable":         (*Renderer).WebEnable,
	"obs_recall":         (*Renderer).ObsRecall,
}

// Render handles known third-party result views; false preserves generic fallback.
func (v *Renderer) Render(name string, item view.Item, args, details map[string]any) bool {
	render := detailViews[name]
	if render != nil {
		render(v, item, args, details)
	}
	return render != nil
}

func New(host extensionapi.DetailHost) *Renderer { return &Renderer{host} }

var copyMap = tooldata.CopyMap
var decodeJSON = tooldata.DecodeJSON
var decodeMap = tooldata.DecodeMap
var stringField = tooldata.StringField
var toolName = tooldata.ToolName
