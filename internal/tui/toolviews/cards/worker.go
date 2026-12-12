// Ported from pi-goui internal/extensions/toolrender/cards/worker.go.

package cards

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/yaocccc/mogu/internal/tui/config"
	detailview "github.com/yaocccc/mogu/internal/tui/toolviews/detail"
	"github.com/yaocccc/mogu/internal/view"
)

// Worker cards consume saved WorkerUiDetails, never the extension's live registry.
// A captured snapshot time freezes historical durations; missing metrics stay absent.
type WorkerCard struct {
	inspectKey                             string
	Index                                  int
	Mode, Title, Objective, Status, Preset string
	Started, Finished                      float64
	Usage                                  map[string]any
}
type WorkerView struct {
	Cards         []WorkerCard
	Status, Text  string
	Now           float64
	Errors        []string
	Authoritative bool
	Result        map[string]any
}

func workerMap(v any) map[string]any { m, _ := v.(map[string]any); return m }
func workerArray(v any) []any        { a, _ := v.([]any); return a }

var workerNumber = detailview.WorkerNumber

func workerFirst(values ...string) string {
	for _, s := range values {
		if s != "" {
			return s
		}
	}
	return ""
}
func (r *Renderer) WorkerCardFrom(m map[string]any, position int) WorkerCard {
	result := workerMap(m["result"])
	c := WorkerCard{Index: position, Mode: r.String(m, "mode"), Title: r.String(m, "title"), Objective: r.String(m, "objective"), Status: r.String(m, "status"), Preset: r.String(m, "resolvedPreset", "requestedPreset", "preset"), Started: workerNumber(m, "startedAt"), Finished: workerNumber(m, "finishedAt"), Usage: workerMap(m["usage"])}
	if _, ok := m["index"]; ok {
		c.Index = int(workerNumber(m, "index"))
	}
	execution := workerMap(result["execution"])
	if c.Usage == nil {
		c.Usage = workerMap(execution["usage"])
	}
	if status := r.String(result, "status"); status == "blocked" || status == "failed" || status == "cancelled" {
		c.Status = status
	}
	return c
}
func (r *Renderer) WorkerData(item view.Item) WorkerView {
	return r.workerData(item, detailview.ReadWorkerSnapshot(item))
}

func (r *Renderer) workerData(item view.Item, snapshot detailview.WorkerSnapshot) WorkerView {
	details := snapshot.Details
	v := WorkerView{Status: r.String(details, "status")}
	if snapshot.Authoritative {
		// Do not decode content at all when authoritative UI details are available.
		v.Authoritative = true
		v.Result = workerMap(details["payload"])
		v.Status = workerFirst(v.Status, r.String(v.Result, "status"))
		v.Now = workerNumber(details, "snapshotAt")
		if v.Now == 0 {
			v.Now = workerNumber(details, "finishedAt")
		}
		for _, slot := range snapshot.Tasks {
			c := r.WorkerCardFrom(slot.Input, slot.Position)
			c.inspectKey = slot.Key
			v.Cards = append(v.Cards, c)
		}
		for _, value := range workerArray(details["controlErrors"]) {
			if s := r.String(workerMap(value), "message"); s != "" {
				v.Errors = append(v.Errors, s)
			}
		}
		return v
	}
	root := snapshot.Root
	v.Result = root
	v.Status = workerFirst(v.Status, r.String(root, "status"))
	if root == nil {
		v.Text = item.Text
	}
	for _, slot := range snapshot.Tasks {
		state, res := slot.State, workerMap(slot.Result)
		c := r.WorkerCardFrom(slot.Input, slot.Position)
		c.inspectKey = slot.Key
		c.Status = workerFirst(r.String(res, "status"), r.String(state, "status"), v.Status)
		if c.Status == "" {
			if item.Error {
				c.Status = "failed"
			} else if item.Running {
				c.Status = "queued"
			} else {
				c.Status = "unknown"
			}
		}
		execution := workerMap(res["execution"])
		c.Preset = workerFirst(r.String(execution, "resolved_preset", "requested_preset"), c.Preset)
		c.Usage = workerMap(execution["usage"])
		v.Cards = append(v.Cards, c)
	}
	return v
}

var workerStatus = detailview.WorkerStatusStyle

func (v WorkerView) overall(item view.Item) string {
	if item.Error {
		return "failed"
	}
	// Explicit terminal failures outrank an outer tool invocation's successful ACK.
	for _, status := range []string{"failed", "blocked", "cancelled", "canceled", "cancelling", "running", "queued"} {
		if v.Status == status {
			return status
		}
		for _, c := range v.Cards {
			if c.Status == status {
				return status
			}
		}
	}
	if len(v.Cards) > 0 {
		for _, c := range v.Cards {
			if c.Status != "completed" && c.Status != "passed" {
				return "unknown"
			}
		}
		return "completed"
	}
	if v.Status != "" {
		return v.Status
	}
	if item.Running {
		return "running"
	}
	return "unknown"
}
func (r *Renderer) WorkerHeader(item view.Item, v WorkerView, expanded bool, theme config.Theme, width int) string {
	width = min(width, 80)
	arrow := "›"
	if expanded {
		arrow = "⌄"
	}
	status := v.overall(item)
	icon, color := workerStatus(status, theme)
	label := "worker"
	if len(v.Cards) > 0 {
		counts := make(map[string]int)
		var modes []string
		for _, card := range v.Cards {
			mode := strings.TrimSpace(r.OneLine(card.Mode))
			if mode == "" {
				modes = nil
				break
			}
			if counts[mode] == 0 {
				modes = append(modes, mode)
			}
			counts[mode]++
		}
		if len(modes) == 0 {
			label += fmt.Sprintf(tr(theme, " · %d tasks", " · %d 个任务"), len(v.Cards))
		} else {
			for i, mode := range modes {
				modes[i] = fmt.Sprintf("%d %s", counts[mode], mode)
			}
			label += " · " + strings.Join(modes, ", ")
		}
	}
	label += " · " + detailview.StatusLabel(theme, status)
	header := r.Paint(arrow, theme.Muted) + " " + r.Paint(icon, color) + " " + r.Paint(label, theme.Text)
	return r.Badge(header, r.Tokens(item.EstimatedTokens, theme), width, 24, false)
}
func WorkerDuration(c WorkerCard, now float64) string {
	return detailview.FormatWorkerDuration(c.Started, c.Finished, now)
}
func workerTokens(n float64) string {
	if n >= 1e6 {
		return fmt.Sprintf("%.1fM", n/1e6)
	}
	if n >= 1000 {
		return fmt.Sprintf("%.0fk", n/1000)
	}
	return fmt.Sprintf("%.0f", n)
}

// The optional theme selects the UI language; omitted means English.
func (r *Renderer) WorkerRuntime(c WorkerCard, now float64, themes ...config.Theme) string {
	var theme config.Theme
	if len(themes) > 0 {
		theme = themes[0]
	}
	var parts []string
	if c.Preset != "" {
		parts = append(parts, c.Preset)
	}
	if n := workerNumber(c.Usage, "turns"); n > 0 {
		parts = append(parts, fmt.Sprintf(tr(theme, "%.0f turns", "%.0f 轮"), n))
	}
	var usage []string
	if n := workerNumber(c.Usage, "lastInput"); n > 0 {
		usage = append(usage, "↑"+workerTokens(n))
	}
	if n := workerNumber(c.Usage, "output"); n > 0 {
		usage = append(usage, "↓"+workerTokens(n))
	}
	if len(usage) > 0 {
		parts = append(parts, strings.Join(usage, " "))
	}
	if duration := WorkerDuration(c, now); duration != "" {
		parts = append(parts, duration)
	}
	return r.OneLine(strings.Join(parts, " · "))
}

func WorkerTaskID(item view.Item, index int, position int) string {
	// Native indices are stable; position disambiguates malformed duplicate indices.
	return fmt.Sprintf("worker-task:%s:%d:%d", item.ID, index, position)
}

func (r *Renderer) WorkerDetailRows(item view.Item, theme config.Theme, _ Options, width int) ([]string, []Block) {
	return r.workerDetailRows(item, theme, width, r.WorkerData(item))
}

// borderless reports the minimal transcript styles, whose host frame draws
// no lines and whose cards keep at most two UI indent levels.
func borderless(theme config.Theme) bool {
	return theme.MessageStyle == config.MessageStyle2 || theme.MessageStyle == config.MessageStyle3
}

func (r *Renderer) workerDetailRows(item view.Item, theme config.Theme, width int, v WorkerView) ([]string, []Block) {
	width = max(1, width)
	var rows []string
	var blocks []Block
	line := func(s, color string) { rows = append(rows, r.Wrap(r.Paint(r.Clean(s), color), width)...) }
	for _, err := range v.Errors {
		line(tr(theme, "Control error: ", "控制错误：")+err, theme.Error)
	}
	// Tasks form a table: titles on the left, runtime right-aligned in one
	// column. Runtime keeps its width; long titles are clipped.
	titles, infos := make([]string, len(v.Cards)), make([]string, len(v.Cards))
	titleWidth, infoWidth := 0, 0
	for i, c := range v.Cards {
		titles[i] = workerFirst(strings.TrimSpace(r.OneLine(c.Title)), strings.TrimSpace(r.OneLine(c.Objective)), r.OneLine(c.Mode), tr(theme, "task", "任务"))
		infos[i] = r.WorkerRuntime(c, v.Now, theme)
		titleWidth, infoWidth = max(titleWidth, ansi.StringWidth(titles[i])), max(infoWidth, ansi.StringWidth(infos[i]))
	}
	const gap = 2
	if infoWidth > 0 {
		titleWidth = min(titleWidth, max(0, width-2-gap-infoWidth)) // icon and its space
	}
	for i, c := range v.Cards {
		start := len(rows)
		icon, color := workerStatus(c.Status, theme)
		title, info := r.Fit(titles[i], titleWidth), infos[i]
		row := r.Paint(icon, color) + " " + r.Paint(title, theme.Text)
		if info != "" {
			pad := titleWidth - ansi.StringWidth(title) + gap + infoWidth - ansi.StringWidth(info)
			row += strings.Repeat(" ", pad) + r.Paint(info, theme.Muted)
		}
		rows = append(rows, r.Fit(row, width))
		block := Block{ID: WorkerTaskID(item, c.Index, i), Role: "workerTask", MessageIndex: item.MessageIndex, Start: start, End: len(rows), Expanded: true}
		if c.inspectKey != "" {
			block.InspectorParent, block.InspectorTask = item.ID, c.inspectKey
		}
		blocks = append(blocks, block)
	}
	if len(v.Cards) == 0 || v.Result["summary"] != nil || v.Result["error"] != nil || v.Result["validation_errors"] != nil {
		workerResult(v.Result, line, theme)
	}
	if !v.Authoritative && v.Text != "" {
		line(v.Text, theme.Text)
	}
	if len(rows) == 0 {
		line(tr(theme, "No task details available", "没有任务详情"), theme.Muted)
	}
	return rows, blocks
}

// workerResult lists batch result fields in a fixed order.
func workerResult(result map[string]any, line func(string, string), theme config.Theme) {
	for _, field := range []struct{ key, en, zh string }{{"summary", "Result:", "结果:"}, {"changed_files", "Files", "文件"}, {"validation", "Verification", "验证"}, {"acceptance", "Acceptance", "验收"}, {"findings", "Findings", "发现"}, {"risks", "Risks", "风险"}, {"error", "Error", "错误"}, {"validation_errors", "Validation errors", "校验错误"}, {"message", "Message", "消息"}, {"reason", "Reason", "原因"}, {"recommended_next_action", "Next action", "下一步"}, {"out_of_scope", "Out of scope", "范围外"}} {
		value, ok := result[field.key]
		if !ok || value == nil {
			continue
		}
		values := workerArray(value)
		if values == nil {
			values = []any{value}
		}
		if len(values) == 0 {
			continue
		}
		line(tr(theme, field.en, field.zh), theme.Accent)
		for _, v := range values {
			if m := workerMap(v); m != nil {
				// Only meaningful result fields; never serialize arbitrary execution objects.
				var parts []string
				for _, key := range []string{"severity", "file", "path", "location", "command", "criterion", "result", "problem", "evidence", "details", "message", "recommendation", "errors"} {
					if s, ok := m[key].(string); ok && s != "" {
						parts = append(parts, s)
					} else if list := workerArray(m[key]); len(list) > 0 {
						for _, x := range list {
							if s, ok := x.(string); ok {
								parts = append(parts, s)
							}
						}
					}
				}
				if len(parts) > 0 {
					line("• "+strings.Join(parts, " · "), theme.Text)
				}
			} else if s, ok := v.(string); ok && s != "" {
				line("• "+s, theme.Text)
			}
		}
	}
}
func (r *Renderer) WorkerLayout(item view.Item, theme config.Theme, opts Options, width int) ([]string, []Block) {
	width = max(1, width)
	expanded := r.Expanded(item.ID, opts)
	snapshot := detailview.ReadWorkerSnapshot(item)
	if expanded {
		snapshot.ResolveKeys()
	}
	v := r.workerData(item, snapshot)
	rows := []string{r.WorkerHeader(item, v, expanded, theme, width)}
	blocks := []Block{{ID: item.ID, Role: item.Role, MessageIndex: item.MessageIndex, Start: 0, End: 1, Foldable: true, Expanded: expanded}}
	if !expanded {
		return rows, blocks
	}
	contentWidth := width
	offset := 1
	// style1 results use a single gutter without a title row, like style2/3.
	flat := borderless(theme) || theme.MessageStyle == config.MessageStyle1
	if width >= 8 {
		contentWidth = width - 4
		if !flat {
			offset++ // The bordered frame's title row.
		}
	}
	detail, children := r.workerDetailRows(item, theme, contentWidth, v)
	if width >= 8 {
		title := "worker"
		var cardWidth int
		detail, cardWidth = r.Compact(detail, title, width)
		detail = r.Frame(detail, title, cardWidth, "worker", false, width, theme)
	}
	rows = append(rows, detail...)
	blocks[0].End = len(rows)
	for _, b := range children {
		b.Start += offset
		b.End += offset
		blocks = append(blocks, b)
	}
	return rows, blocks
}
