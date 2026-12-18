package tui

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/render/tooldata"
	"github.com/yaocccc/mogu/internal/view"
)

// A recording is an ordered execution log, not another interactive transcript.
// Only local display folds are interactive, never links to further recordings.
type childLog struct {
	render.DisplayPage
	theme config.Theme
	width int
	folds map[string]bool
}

// Indent only whole containers. Keep partial streaming output verbatim, and
// preserve key order, duplicate keys and number spellings in complete payloads.
func logText(text string) string {
	text = render.Clean(text)
	s := strings.TrimSpace(text)
	if len(s) > 1 && (s[0] == '{' && s[len(s)-1] == '}' || s[0] == '[' && s[len(s)-1] == ']') {
		var pretty bytes.Buffer
		if json.Indent(&pretty, []byte(s), "", "  ") == nil {
			return pretty.String()
		}
	}
	return text
}

func logPayload(raw json.RawMessage, fallback string) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return fallback
	}
	var s string
	if raw[0] == '"' && json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}

func (l *childLog) add(text, color string) {
	if text == "" {
		return
	}
	// Style after wrapping: a multiline style would pad every short line
	// to the longest one, and a scrolled row must own its ANSI state.
	for _, row := range render.StyledLines(logText(text), "", l.width) {
		l.Lines = append(l.Lines, paint(row, color))
	}
}

func (l *childLog) value(label, text, color string) {
	if text != "" {
		l.add(label, l.theme.Muted)
		l.add(text, color)
	}
}

func (l *childLog) appendPage(page render.DisplayPage) {
	for _, b := range page.Targets {
		b.Start += len(l.Lines)
		b.End += len(l.Lines)
		l.Targets = append(l.Targets, b)
	}
	l.Lines = append(l.Lines, page.Lines...)
	l.LiveSecond = max(l.LiveSecond, page.LiveSecond)
}

type logEntryKey struct {
	role, text, thought, name, hint, args, details string
	running, failed, result, thinking, stopped     bool
	collapseTools                                  bool
	path                                           string
	display                                        *view.ToolDisplay // immutable projection
}

type cachedLogEntry struct {
	key  logEntryKey
	page render.DisplayPage
}

// A click only invalidates the entry containing the affected header.
func (e *cachedLogEntry) foldChanged(folds map[string]bool) bool {
	for _, b := range e.page.Targets {
		if open, set := folds[b.ID]; set && open != b.Expanded {
			return true
		}
	}
	return false
}

// Each poll can replace the entire array, including a tool that gained a
// result under the same ID. Rewrap only the entries whose visible data changed.
func (l *childLog) recording(w *childPage, second int64) {
	next := make([]cachedLogEntry, len(w.items))
	for i, item := range w.items {
		var prev cachedLogEntry
		if i < len(w.log) && w.docWidth == l.width && w.docTheme == l.theme {
			prev = w.log[i]
		}
		args, details := item.LayoutJSONKeys(prev.key.args, prev.key.details)
		key := logEntryKey{
			role: item.Role, text: item.Text, thought: item.Thinking, name: item.ToolName,
			hint: item.ToolHint, args: args, details: details, running: item.Running,
			failed: item.Error, result: item.HasResult, thinking: w.thinking, stopped: item.Running && w.done(),
			collapseTools: w.row.Open.CollapseTools && (render.IsTool(item.Role) || item.Role == "bash"),
		}
		if render.HasMessageDetail(item) {
			key.display = item.Display
		}
		// Preserve folds across result updates and sliding recording windows.
		if key.collapseTools || key.display != nil {
			if item.ID != "" {
				key.path = fmt.Sprintf("item:%q", item.ID)
			} else {
				key.path = fmt.Sprintf("#%d", w.omitted+i)
			}
		}
		if prev.key != key || prev.foldChanged(l.folds) || prev.page.LiveSecond != 0 && prev.page.LiveSecond != second {
			entry := childLog{theme: l.theme, width: l.width, folds: l.folds}
			entry.entry(item, key)
			prev = cachedLogEntry{key, entry.DisplayPage}
		}
		next[i] = prev
		l.appendPage(prev.page)
	}
	w.log = next
}

func (l *childLog) entry(item view.Item, key logEntryKey) {
	th := l.theme
	tr := th.Language.Text
	if key.thinking {
		thought := item.Thinking
		if item.Role == "thinking" {
			thought = cmp.Or(item.Text, thought)
		}
		l.value(tr("Thinking", "思考"), thought, th.Muted)
	}
	if item.Role == "thinking" {
		return
	}
	color := th.Text
	if item.Error {
		color = th.Error
	}
	if key.display != nil {
		if item.Error {
			l.add(tr("Failed", "失败"), th.Error)
		}
		l.appendPage(render.DisplayMessage(item, th, l.width, l.folds, key.path))
		return
	}
	if !render.IsTool(item.Role) && item.Role != "bash" {
		message := item.Text
		if message == "" && item.Error {
			message = tr("Failed", "失败")
		}
		l.add(message, color)
		return
	}
	name := cmp.Or(line(item.ToolName), item.Role)
	mark, tone, state, stateColor := "✓", "success", "", th.Accent
	switch {
	case item.Error:
		mark, tone, state, stateColor = "✗", "danger", tr(" · Failed", " · 失败"), th.Error
	case item.Running && !key.stopped:
		mark, tone, state = "○", "accent", tr(" · Running", " · 运行中")
	case item.Running || !item.HasResult:
		mark, tone, state, stateColor = "–", "warning", tr(" · No result (interrupted)", " · 没有结果（已中断）"), th.Warning
	}
	if key.collapseTools {
		id := key.path
		if item.Text == "" && !hasLogPayload(key.args, item.ToolHint) && !hasLogPayload(key.details, "") {
			id = ""
		}
		row := view.DisplayRow{Marker: []view.PluginSpan{{Text: mark, Tone: tone}}}
		if id != "" && !l.folds[id] {
			state = ""
			row.Hint = []view.PluginSpan{{Text: l.toolHint(item, key), Tone: "muted"}}
		}
		row.Spans = []view.PluginSpan{{Text: name + state, Tone: "accent"}}
		l.appendPage(render.DisplayFoldHeader(row, th, l.width, l.folds, id))
		if id == "" || !l.folds[id] {
			return
		}
	} else {
		l.add(name+state, stateColor)
	}
	l.value(tr("Arguments", "参数"), logPayload(item.Arguments, item.ToolHint), th.Text)
	l.value(tr("Output", "输出"), item.Text, color)
	l.value(tr("Details", "详情"), logPayload(item.Details, ""), th.Muted)
}

// Match logPayload's empty cases without unquoting a hidden body.
func hasLogPayload(raw, fallback string) bool {
	switch strings.TrimSpace(raw) {
	case "", "null":
		return fallback != ""
	case `""`:
		return false
	}
	return true
}

func logPreview(s string) string {
	if len(s) > 1024 {
		n := 1024
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n]
	}
	first, _, _ := strings.Cut(s, "\n")
	return line(first)
}

func (l *childLog) toolHint(item view.Item, key logEntryKey) string {
	if hint := logPreview(item.ToolHint); hint != "" {
		return hint
	}
	const maxHintArgs = 4 << 10
	if len(item.Arguments) <= maxHintArgs {
		fields := tooldata.DecodeMap(item.Arguments)
		if target := tooldata.StringField(fields, "command", "cmd", "path", "file_path", "filePath", "filename", "query", "pattern", "url"); target != "" {
			return logPreview(target)
		}
	}
	if item.Text != "" {
		return logPreview(item.Text)
	}
	if item.Running && !key.stopped {
		return l.theme.Language.Text("Waiting for output…", "等待输出…")
	}
	if len(item.Arguments) <= maxHintArgs {
		return logPreview(logPayload(item.Arguments, ""))
	}
	return logPreview(key.args)
}

func logSpans(spans []view.PluginSpan) string {
	var b strings.Builder
	for _, s := range spans {
		b.WriteString(s.Text)
	}
	return b.String()
}

// Flatten the declared header, brief or report for the log. Never
// follow another row's action or infer the contract from the parent payload.
func (l *childLog) blocks(path string, blocks []view.DisplayBlock) {
	for i, b := range blocks {
		id := fmt.Sprintf("%s/%d", path, i)
		switch b.Kind {
		case "section":
			l.add(b.Label, l.theme.Muted)
			l.blocks(id, b.Blocks)
		case "list":
			for j, row := range b.Rows {
				key := fmt.Sprintf("%s/%d", id, j)
				if row.Collapsed {
					l.appendPage(render.DisplayFoldHeader(row, l.theme, l.width, l.folds, render.Variant(len(row.Blocks) != 0, key, "")))
					if !l.folds[key] {
						continue
					}
				} else {
					l.add(logSpans(row.Spans), l.theme.Accent)
					l.add(logSpans(row.Hint), l.theme.Muted)
					l.add(logSpans(row.Meta), l.theme.Text)
				}
				l.blocks(key, row.Blocks)
			}
		case "line", "text", "field", "heading", "code", "output", "markdown":
			l.value(b.Label, cmp.Or(logSpans(b.Spans), b.Text), l.theme.Text)
		}
		if b.Omitted > 0 {
			l.add(fmt.Sprintf(l.theme.Language.Text("… %d more", "… 还有 %d 项"), b.Omitted), l.theme.Muted)
		}
	}
}

func (m *Model) childLogRows(w *childPage, width int) render.DocumentRows {
	th := m.opts.Theme
	second := time.Now().Unix()
	if !w.dirty && w.docWidth == width && w.docTheme == th && (w.logSecond == 0 || w.logSecond == second) {
		return w.rows
	}
	l := childLog{theme: th, width: width, folds: m.inspector.folds}
	l.blocks("header", w.row.Open.Header)
	if w.fallback != "" {
		l.add(m.childReasonText(w.fallback), th.Warning)
	}
	if w.loaded || w.fallback != "" {
		hasTask := false
		for _, item := range w.items {
			if item.Role == "user" && strings.TrimSpace(item.Text) != "" {
				hasTask = true
				break
			}
		}
		if !hasTask {
			l.blocks("intro", w.row.Open.Intro)
		}
		if w.fallback != "" || w.incomplete || w.ended && len(w.items) == 0 {
			l.blocks("blocks", w.row.Blocks)
		}
	}
	if w.omitted > 0 {
		l.add(fmt.Sprintf(m.tr("%d earlier items omitted", "已省略较早的 %d 项内容"), w.omitted), th.Muted)
	}
	l.recording(w, second)
	switch {
	case w.halted:
		l.add(m.tr("Disconnected", "连接已断开"), th.Warning)
	case w.incomplete:
		l.add(m.childIncompleteNote(w), th.Warning)
	case w.ended && w.status != "completed":
		l.add(line(w.status), th.Warning)
	}
	l.add(w.errText, th.Error)
	if !w.done() && len(w.items) == 0 {
		l.add(m.tr("Reading session…", "正在读取会话…"), th.Muted)
	} else if len(l.Lines) == 0 {
		l.add(m.tr("No messages yet", "还没有消息"), th.Muted)
	}
	w.rows, w.logTargets, w.logSecond = render.PlainRows(l.Lines), l.Targets, l.LiveSecond
	w.dirty, w.docWidth, w.docTheme = false, width, th
	return w.rows
}
