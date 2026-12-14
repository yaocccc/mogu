// Package toolviews provides the tool cards and inspector details of specific
// tools (Worker, ask_question, update_plan, web tools, …) behind the optional
// render.ToolViews hooks. The render core stays generic; this package can be
// replaced or moved into a plugin as a whole.
//
// Ported from pi-goui internal/extensions/toolrender (views.go) and
// internal/extensions/hostui/inspector.go.
package toolviews

import (
	"strings"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/extensionapi"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/toolviews/cards"
	"github.com/yaocccc/mogu/internal/tui/toolviews/detail"
	"github.com/yaocccc/mogu/internal/view"
)

// New assembles a fresh immutable provider for render.Options.Tools. Mutable
// output belongs to each rendering call; the host chooses explicitly whether
// to install these views.
func New() *render.ToolViews {
	return &render.ToolViews{
		Policy: cards.Policy,
		Layout: func(host extensionapi.CardHost, item view.Item, theme config.Theme, opts extensionapi.CardOptions, width int) ([]string, []extensionapi.Block, bool) {
			return cards.New(host).Layout(item, theme, opts, width)
		},
		Detail: func(host extensionapi.CardHost, item view.Item, theme config.Theme, width int) ([]string, bool) {
			return cards.New(host).Detail(item, theme, width)
		},
		FullDetail: func(host extensionapi.DetailHost, name string, item view.Item, args, detailsMap map[string]any) bool {
			return detail.New(host).Render(name, item, args, detailsMap)
		},
	}
}

// InspectableCollection reports whether item is a collection card (a Worker
// batch) whose rows are inspected one by one instead of the card as a whole.
func InspectableCollection(item view.Item) bool {
	return render.IsTool(item.Role) && (item.ToolName == "worker" || strings.HasSuffix(item.ToolName, ".worker"))
}

// WorkerTask resolves one task of a Worker batch item by its stable key. It
// returns the task as a standalone item and its title.
func WorkerTask(item view.Item, key string) (view.Item, string, bool) {
	return detail.WorkerTaskResult(item, key)
}

// WorkerTaskIndex is the index that addresses the recording of the task with
// key (proto.WorkerTranscriptParams.Task); false for legacy batches.
func WorkerTaskIndex(item view.Item, key string) (int, bool) {
	return detail.WorkerTaskIndex(item, key)
}

// WorkerTaskSummary renders the brief detail page of one Worker task from the
// batch item's details alone; reason says why no full transcript is shown.
// item is a task resolved by WorkerTask.
func WorkerTaskSummary(item view.Item, reason string, theme config.Theme, width int) []string {
	// Use the detail host's wrapping and result formatting, but never pass
	// the snapshot to its generic fallback for unconsumed fields.
	brief := &render.ToolViews{FullDetail: func(host extensionapi.DetailHost, _ string, _ view.Item, _, _ map[string]any) bool {
		detail.New(host).WorkerTaskSummary(item, reason)
		return true
	}}
	return render.ToolResultRows(view.Item{ToolName: "worker"}, theme, width, brief)
}
