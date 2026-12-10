// Ported from pi-goui internal/extensions/toolrender/cards/worker.go.

package cards

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/yaocccc/mogu/internal/tui/config"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
	detailview "github.com/yaocccc/mogu/internal/tui/toolviews/detail"
	"github.com/yaocccc/mogu/internal/view"
)

// Worker cards consume saved WorkerUiDetails, never the extension's live registry.
// A captured snapshot time freezes historical durations; missing metrics stay absent.
type WorkerCard struct {
	inspectKey                                                                   string
	Index                                                                        int
	Mode, Title, Objective, Status, Preset, Model, SessionMode, Phase, PhaseCode string
	Started, Finished                                                            float64
	Usage, Result                                                                map[string]any
	Activities                                                                   []any
	ToolCalls                                                                    int
}
type WorkerView struct {
	Cards               []WorkerCard
	Status, Batch, Text string
	Now                 float64
	Errors              []string
	Authoritative       bool
	Result              map[string]any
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
	c := WorkerCard{ToolCalls: int(workerNumber(m, "toolCalls")), Index: position, Mode: r.String(m, "mode"), Title: r.String(m, "title"), Objective: r.String(m, "objective"), Status: r.String(m, "status"), Preset: r.String(m, "resolvedPreset", "requestedPreset", "preset"), Model: r.String(m, "modelId"), SessionMode: r.String(m, "sessionMode"), Phase: r.String(m, "phase"), PhaseCode: r.String(m, "phaseCode"), Started: workerNumber(m, "startedAt"), Finished: workerNumber(m, "finishedAt"), Usage: workerMap(m["usage"]), Result: workerMap(m["result"]), Activities: workerArray(m["activities"])}
	if _, ok := m["index"]; ok {
		c.Index = int(workerNumber(m, "index"))
	}
	execution := workerMap(c.Result["execution"])
	c.Model = workerFirst(r.String(execution, "actual_model_id"), c.Model)
	if c.Usage == nil {
		c.Usage = workerMap(execution["usage"])
	}
	if status := r.String(c.Result, "status"); status == "blocked" || status == "failed" || status == "cancelled" {
		c.Status = status
	}
	return c
}
func (r *Renderer) WorkerData(item view.Item) WorkerView {
	return r.workerData(item, detailview.ReadWorkerSnapshot(item))
}

func (r *Renderer) workerData(item view.Item, snapshot detailview.WorkerSnapshot) WorkerView {
	args, details := snapshot.Args, snapshot.Details
	v := WorkerView{Batch: workerFirst(r.String(details, "batchId"), r.String(args, "batchId")), Status: r.String(details, "status")}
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
	v.Batch = workerFirst(v.Batch, r.String(root, "batchId"))
	if root == nil {
		v.Text = item.Text
	}
	for _, slot := range snapshot.Tasks {
		state, res := slot.State, workerMap(slot.Result)
		c := r.WorkerCardFrom(slot.Input, slot.Position)
		c.inspectKey = slot.Key
		c.Result = res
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
		c.Model = r.String(execution, "actual_model_id", "resolved_model_id")
		c.SessionMode = workerFirst(r.String(execution, "session_mode"), c.SessionMode)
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
		label += fmt.Sprintf(tr(theme, " · %d tasks", " · %d 个任务"), len(v.Cards))
	}
	label += " · " + detailview.StatusLabel(theme, status)
	if v.Batch != "" {
		label += " · " + r.OneLine(v.Batch)
	}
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

// Unknown/legacy phases remain visible; display text is never a protocol.
func WorkerSlotNotice(code string) bool {
	return code == "waiting_slot" || code == "slot_acquired"
}

func (r *Renderer) WorkerDetailRows(item view.Item, theme config.Theme, _ Options, width int) ([]string, []Block) {
	return r.workerDetailRows(item, theme, width, r.WorkerData(item), false)
}

// borderless reports the minimal transcript styles, whose host frame draws
// no lines and whose cards keep at most two UI indent levels.
func borderless(theme config.Theme) bool {
	return theme.MessageStyle == config.MessageStyle2 || theme.MessageStyle == config.MessageStyle3
}

// flat drops the card's own nested indents and separator lines; the host
// tool row and its result already provide both indent levels.
func (r *Renderer) workerDetailRows(item view.Item, theme config.Theme, width int, v WorkerView, flat bool) ([]string, []Block) {
	width = max(1, width)
	var rows []string
	var blocks []Block
	var separators []int
	line := func(s, color string) { rows = append(rows, r.Wrap(r.Paint(r.Clean(s), color), width)...) }
	for _, err := range v.Errors {
		line(tr(theme, "Control error: ", "控制错误：")+err, theme.Error)
	}
	for i, c := range v.Cards {
		if i > 0 {
			separators = append(separators, len(rows))
			rows = append(rows, "")
		}
		start := len(rows)
		icon, color := workerStatus(c.Status, theme)
		header := r.OneLine(workerFirst(c.Mode, tr(theme, "task", "任务")))
		if info := r.WorkerRuntime(c, v.Now, theme); info != "" {
			header += " · " + info
		}
		rows = append(rows, r.Fit(r.Paint(icon, color)+" "+r.Paint(header, theme.Text), width))
		section := func(marker, shade string, lines []string) {
			if len(lines) == 0 {
				return
			}
			first := true
			for _, text := range lines {
				// On tiny terminals omit decoration rather than losing content width.
				prefixWidth, markerIndent := 2, "  "
				if flat {
					prefixWidth, markerIndent = 0, ""
				}
				if marker != "" {
					prefixWidth += 2
				}
				if width <= prefixWidth {
					prefixWidth = 0
				}
				for _, row := range r.Wrap(r.Paint(r.Clean(text), theme.Text), width-prefixWidth) {
					prefix := ""
					if prefixWidth > 0 {
						prefix = strings.Repeat(" ", prefixWidth)
						if first && marker != "" {
							prefix = markerIndent + r.Paint(marker, shade) + " "
						}
					}
					rows = append(rows, prefix+row)
					first = false
				}
			}
		}
		if description := workerFirst(strings.TrimSpace(r.Clean(c.Title)), c.Objective); description != "" {
			section("◦", theme.Accent, []string{description})
		}
		steps := r.workerToolRows(c, theme, width, flat)
		rows = append(rows, steps...)
		var conclusion []string
		workerResult(map[string]any{"summary": c.Result["summary"]}, func(s, _ string) {
			conclusion = append(conclusion, s)
		}, theme, false)
		if len(conclusion) > 0 {
			section("", theme.Text, conclusion)
		} else {
			// Tool and thinking activities already appear in the steps list.
			var progress []string
			for _, value := range c.Activities {
				a := workerMap(value)
				kind := r.String(a, "type")
				if kind != "text" && kind != "message" && kind != "phase" {
					continue
				}
				text := r.String(a, "detail")
				if kind == "phase" {
					label := r.String(a, "label")
					if r.String(a, "status") != "failed" && WorkerSlotNotice(r.String(a, "phaseCode")) {
						continue
					}
					text = workerFirst(text, label)
				}
				if strings.TrimSpace(text) != "" {
					progress = append(progress, text)
				}
			}
			if len(progress) == 0 && len(steps) == 0 && !WorkerSlotNotice(c.PhaseCode) {
				switch c.Status {
				case "running", "cancelling":
					progress = append(progress, workerFirst(c.Phase, tr(theme, "Running…", "正在执行中...")))
				case "queued":
					progress = append(progress, workerFirst(c.Phase, tr(theme, "Waiting to run…", "等待执行...")))
				}
			}
			workerResult(map[string]any{"error": c.Result["error"]}, func(s, _ string) {
				progress = append(progress, s)
			}, theme, false)
			section("", theme.Muted, progress)
		}
		block := Block{ID: WorkerTaskID(item, c.Index, i), Role: "workerTask", MessageIndex: item.MessageIndex, Start: start, End: len(rows), Expanded: true}
		if c.inspectKey != "" {
			block.InspectorParent, block.InspectorTask = item.ID, c.inspectKey
		}
		blocks = append(blocks, block)
	}
	if len(v.Cards) == 0 || v.Result["summary"] != nil || v.Result["error"] != nil || v.Result["validation_errors"] != nil {
		workerResult(v.Result, line, theme, true)
	}
	if !v.Authoritative && v.Text != "" {
		line(v.Text, theme.Text)
	}
	if len(rows) == 0 {
		line(tr(theme, "No task details available", "没有任务详情"), theme.Muted)
	}
	// Size separators from real content, so they never stretch the card.
	contentWidth := 1
	for _, row := range rows {
		contentWidth = max(contentWidth, ansi.StringWidth(strings.TrimRight(ansi.Strip(row), " \t")))
	}
	corners, _ := frames.Palette(theme.FramePreset, "worker")
	c := corners[0]
	separatorColor := fmt.Sprintf("#%02x%02x%02x", c[0], c[1], c[2])
	for _, index := range separators {
		if flat {
			break // Whitespace, not a line, separates tasks.
		}
		rows[index] = r.Paint(strings.Repeat("─", min(width, contentWidth)), separatorColor)
	}
	return rows, blocks
}

// workerResult lists result fields in a fixed order; labels adds each
// field's heading. Callers select fields by key, never by heading text.
func workerResult(result map[string]any, line func(string, string), theme config.Theme, labels bool) {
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
		if labels {
			line(tr(theme, field.en, field.zh), theme.Accent)
		}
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
	detail, children := r.workerDetailRows(item, theme, contentWidth, v, flat)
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
