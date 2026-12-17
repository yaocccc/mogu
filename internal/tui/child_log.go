package tui

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// A recording is an ordered execution log, not another interactive transcript.
// Keep its rows selectable and scrollable, without card frames or action targets.
type childLog struct {
	theme config.Theme
	width int
	lines []string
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
		l.lines = append(l.lines, paint(row, color))
	}
}

func (l *childLog) value(label, text, color string) {
	if text != "" {
		l.add(label, l.theme.Muted)
		l.add(text, color)
	}
}

type logEntryKey struct {
	role, text, thought, name, hint, args, details string
	running, failed, result, thinking, stopped     bool
}

type cachedLogEntry struct {
	key   logEntryKey
	lines []string
}

// Each poll can replace the entire array, including a tool that gained a
// result under the same ID. Rewrap only the entries whose visible data changed.
func (l *childLog) recording(w *childPage) {
	next := make([]cachedLogEntry, len(w.items))
	for i, item := range w.items {
		var prev cachedLogEntry
		if i < len(w.log) && w.docWidth == l.width && w.docTheme == l.theme {
			prev = w.log[i]
		}
		args, details := item.LayoutJSONKeys(prev.key.args, prev.key.details)
		key := logEntryKey{item.Role, item.Text, item.Thinking, item.ToolName, item.ToolHint, args, details,
			item.Running, item.Error, item.HasResult, w.thinking, item.Running && w.done()}
		if prev.key != key {
			entry := childLog{theme: l.theme, width: l.width}
			entry.entry(item, w.thinking, key.stopped)
			prev = cachedLogEntry{key, entry.lines}
		}
		next[i] = prev
		l.lines = append(l.lines, prev.lines...)
	}
	w.log = next
}

func (l *childLog) entry(item view.Item, thinking, stopped bool) {
	th := l.theme
	tr := th.Language.Text
	if thinking {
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
	if !render.IsTool(item.Role) && item.Role != "bash" {
		message := item.Text
		if message == "" && item.Error {
			message = tr("Failed", "失败")
		}
		l.add(message, color)
		return
	}
	name := cmp.Or(line(item.ToolName), item.Role)
	switch {
	case item.Error:
		l.add(name+tr(" · Failed", " · 失败"), th.Error)
	case item.Running && !stopped:
		l.add(name+tr(" · Running", " · 运行中"), th.Accent)
	case item.Running || !item.HasResult:
		l.add(name+tr(" · No result (interrupted)", " · 没有结果（已中断）"), th.Warning)
	default:
		l.add(name, th.Accent)
	}
	l.value(tr("Arguments", "参数"), logPayload(item.Arguments, item.ToolHint), th.Text)
	l.value(tr("Output", "输出"), item.Text, color)
	l.value(tr("Details", "详情"), logPayload(item.Details, ""), th.Muted)
}

func logSpans(spans []view.PluginSpan) string {
	var b strings.Builder
	for _, s := range spans {
		b.WriteString(s.Text)
	}
	return b.String()
}

// Flatten the declared brief/report only when the recording needs it. Never
// follow another row's action or infer the contract from the parent payload.
func (l *childLog) blocks(blocks []view.DisplayBlock) {
	for _, b := range blocks {
		switch b.Kind {
		case "section":
			l.add(b.Label, l.theme.Muted)
			l.blocks(b.Blocks)
		case "list":
			for _, row := range b.Rows {
				l.add(logSpans(row.Spans), l.theme.Accent)
				l.add(logSpans(row.Hint), l.theme.Muted)
				l.add(logSpans(row.Meta), l.theme.Text)
				l.blocks(row.Blocks)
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
	if !w.dirty && w.docWidth == width && w.docTheme == th {
		return w.rows
	}
	l := childLog{theme: th, width: width}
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
			l.blocks(w.row.Open.Intro)
		}
		if w.fallback != "" || w.incomplete || w.ended && len(w.items) == 0 {
			l.blocks(w.row.Blocks)
		}
	}
	if w.omitted > 0 {
		l.add(fmt.Sprintf(m.tr("%d earlier items omitted", "已省略较早的 %d 项内容"), w.omitted), th.Muted)
	}
	l.recording(w)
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
	} else if len(l.lines) == 0 {
		l.add(m.tr("No messages yet", "还没有消息"), th.Muted)
	}
	w.rows = render.PlainRows(l.lines)
	w.dirty, w.docWidth, w.docTheme = false, width, th
	return w.rows
}
