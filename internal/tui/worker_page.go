package tui

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/toolviews"
	"github.com/yaocccc/mogu/internal/view"
)

// A Worker task page shows the task's own conversation read-only, like
// pi-goui's hostui WorkerSession: the daemon replays the recording
// (session.workerTranscript) and the pane renders its items with the same
// transcript renderer as the main session. It polls with the last revision
// while the recording may grow and falls back to the brief page when the
// recording cannot be read. A page belongs to one inspector of one Model.

const (
	actWorker       = "worker"
	workerPollEvery = 500 * time.Millisecond

	// Fallback reasons besides the proto.WorkerTranscript* values.
	workerOldDaemon = "old_daemon" // the daemon lacks session.workerTranscript
	workerUnknown   = "not_found"  // the daemon does not know this task's recording
	workerNested    = "nested"     // a Worker task inside a Worker recording
)

type workerPollMsg struct{ gen uint64 }

type workerPage struct {
	gen     uint64 // unique per Model; tags requests and poll ticks
	tab     int
	session string
	toolID  string
	task    int
	connGen uint64 // connection that opened the inspector
	epoch   uint64 // original writer, never refreshed by polls

	pending, ticking bool
	loaded           bool // a first reply arrived
	halted           bool // the tab was rebound: no further reads
	failed           bool // a read failed after content was shown

	revision                uint64
	items                   []view.Item
	omitted                 int
	model                   string
	busy, ended, incomplete bool
	status, reason, errText string
	fallback                string // non-empty: no transcript, why (reason code)

	thinking, expanded bool
	folds              map[string]bool
	follow             bool
	contractOpen       bool
	contractPreview    string
	savedOffset        int // conversation position while reading the contract
	savedFollow        bool
	// Folded long lists in user messages (worker_format.go): toggled keys
	// and the visible toggles in document cells.
	inputExpanded map[string]bool
	inputActions  []workerInputAction

	cache    render.TranscriptCache
	doc      render.Document
	rows     render.DocumentRows
	head     int // pane rows above the document (the "omitted" note)
	dirty    bool
	docWidth int
	docTheme config.Theme
	docTools *render.ToolViews

	// The result frame under the inspect button (inspector.go).
	frame  *render.Block
	bottom int
}

// done: nothing more will be read.
func (w *workerPage) done() bool { return w.ended || w.fallback != "" || w.halted || w.failed }

// conversation: the page shows the recording, not the brief fallback.
func (w *workerPage) conversation() bool { return w != nil && w.fallback == "" }

// newWorkerPage starts the page for task key of the Worker batch item on tab t.
func (m *Model) newWorkerPage(t *tab, item view.Item, key string) *workerPage {
	m.workerGen++
	w := &workerPage{gen: m.workerGen, tab: t.id, session: t.session, toolID: item.ToolID, connGen: m.generation, epoch: t.epoch,
		thinking: t.thinking, folds: map[string]bool{}, follow: true, dirty: true}
	index, ok := toolviews.WorkerTaskIndex(item, key)
	switch {
	case !ok || item.ToolID == "":
		w.fallback = proto.WorkerTranscriptNotRecorded
	case t.session == "" || item.SegmentID != "" || item.Source != "" && item.Source != t.meta().Source:
		w.fallback = proto.WorkerTranscriptNotLive
	}
	w.task = index
	return w
}

// workerPages visits the open inspector and its parents, innermost first.
func (m *Model) workerPages(yield func(*workerPage) bool) {
	for p := &m.inspector; p != nil; p = p.parent {
		if p.worker != nil && !yield(p.worker) {
			return
		}
	}
}

func (m *Model) workerPageByGen(gen uint64) *workerPage {
	for w := range m.workerPages {
		if w.gen == gen {
			return w
		}
	}
	return nil
}

// pollingPage is the page that still reads: the open one or a parent
// behind a nested inspector.
func (m *Model) pollingPage() *workerPage {
	if !m.inspectorOpen() {
		return nil
	}
	for w := range m.workerPages {
		if !w.done() {
			return w
		}
	}
	return nil
}

// workerCurrent fences both outbound polls and late replies to the original writer.
func (m *Model) workerCurrent(w *workerPage) bool {
	t := m.byID(w.tab)
	if t == nil || t.session != w.session || t.epoch != w.epoch || m.generation != w.connGen {
		w.halted = true
		return false
	}
	return true
}

// requestWorker asks for what changed since the page's revision.
func (m *Model) requestWorker(w *workerPage) tea.Cmd {
	if w == nil || w.pending || w.done() || m.conn == nil || !m.workerCurrent(w) {
		return nil
	}
	w.pending = true
	task := w.task
	return m.call(request{method: proto.MethodSessionWorkerTranscript, session: w.session, tab: w.tab, action: actWorker, version: w.gen},
		proto.WorkerTranscriptParams{Session: w.session, ToolID: w.toolID, Task: &task, Revision: w.revision, BindingEpoch: &w.epoch})
}

// ensureWorkerPoll schedules the next read of a live page (Update).
func (m *Model) ensureWorkerPoll() tea.Cmd {
	w := m.pollingPage()
	if w == nil || w.ticking || w.pending {
		return nil
	}
	w.ticking = true
	gen := w.gen
	return tea.Tick(workerPollEvery, func(time.Time) tea.Msg { return workerPollMsg{gen} })
}

func (m *Model) workerPoll(v workerPollMsg) tea.Cmd {
	w := m.workerPageByGen(v.gen)
	if w == nil {
		return nil // the page closed: polling stops
	}
	w.ticking = false
	return m.requestWorker(w)
}

// workerDisconnected: replies of the old connection never arrive.
func (m *Model) workerDisconnected() {
	for w := range m.workerPages {
		w.pending = false
	}
}

// Only the pending read of the original page and writer may settle.
func (m *Model) settleWorker(r request) *workerPage {
	w := m.workerPageByGen(r.version)
	if w == nil || r.session != w.session || !w.pending {
		return nil
	}
	w.pending = false
	if !m.workerCurrent(w) || w.done() {
		return nil
	}
	return w
}

// workerReady applies a reply; replies for a closed or replaced page drop.
func (m *Model) workerReady(r request, v proto.WorkerTranscript) {
	w := m.settleWorker(r)
	if w == nil {
		return
	}
	if v.Unchanged {
		if w.busy != v.Busy || w.ended != v.Ended {
			w.busy, w.ended, w.dirty = v.Busy, v.Ended, true
		}
		return
	}
	w.loaded, w.dirty = true, true
	w.revision, w.items, w.omitted, w.model = v.Revision, v.Items, v.Omitted, v.Model
	w.busy, w.ended, w.status = v.Busy, v.Ended, v.Status
	w.incomplete, w.reason, w.errText = v.Incomplete, v.Reason, v.Error
}

// workerFailed falls back to the brief page, or keeps what was shown.
func (m *Model) workerFailed(r request, e *proto.Error) {
	w := m.settleWorker(r)
	if w == nil {
		return
	}
	reason := e.Reason
	switch {
	case e.Code == proto.CodeUnknownMethod:
		reason = workerOldDaemon
	case e.Code == proto.CodeNotFound:
		reason = workerUnknown
	case reason == "":
		reason = proto.WorkerTranscriptFailed
	}
	if w.loaded && len(w.items) > 0 {
		w.failed, w.incomplete, w.reason, w.errText, w.busy, w.dirty = true, true, reason, "", false, true
		return
	}
	w.fallback = reason
}

var workerReasons = map[string]text{
	proto.WorkerTranscriptNotLive:     {"Pi is not running for this session; the recording can be read only while it runs", "该会话的 Pi 未运行，只有运行时才能读取记录"},
	proto.WorkerTranscriptUnsupported: {"Reading Worker sessions is unavailable (needs the Worker and pi-ui extensions)", "Worker 会话读取能力不可用（需要 Worker 与 pi-ui 扩展）"},
	proto.WorkerTranscriptNotRecorded: {"This task saved no session recording", "该任务未保存会话记录"},
	proto.WorkerTranscriptMissing:     {"The recording file is missing or was cleaned up", "记录文件不存在或已清理"},
	proto.WorkerTranscriptDenied:      {"No permission to read the recording", "无权读取会话记录"},
	proto.WorkerTranscriptInvalid:     {"The recording is invalid", "会话记录格式无效"},
	workerOldDaemon:                   {"This daemon cannot read Worker sessions", "当前 daemon 不支持读取 Worker 会话"},
	workerUnknown:                     {"The session no longer lists this task's recording", "会话中找不到该任务的记录"},
	workerNested:                      {"Recordings of nested Worker tasks are not available", "嵌套 Worker 任务的记录不可用"},
}

// workerReasonText explains a reason code in the UI language.
func (m *Model) workerReasonText(reason string) string {
	if message, ok := workerReasons[reason]; ok {
		return m.say(message)
	}
	return m.tr("Reading the recording failed", "会话记录读取失败")
}

// workerModelTitle is the task model without its provider, as pi-goui
// titles assistant bubbles with the model ID.
func workerModelTitle(model string) string {
	if _, id, ok := strings.Cut(model, "/"); ok && id != "" {
		return id
	}
	return model
}

func (m *Model) workerStatusRow(w *workerPage, width int) string {
	th := m.opts.Theme
	icon, color := "○ ", th.Muted
	var s string
	switch {
	case !w.loaded:
		s = m.tr("Reading…", "正在读取…")
	case w.incomplete:
		icon, color = "! ", th.Warning
		s = m.tr("Incomplete recording · read-only", "记录不完整 · 只读")
	case w.ended:
		s = m.tr("Read-only", "只读")
		if w.status != "" {
			s += " · " + line(w.status)
		}
	default:
		icon, color = "● ", th.Success
		s = m.tr("Live · read-only", "实时 · 只读")
		if !w.follow {
			s += m.tr(" · Paused", " · 已暂停")
		}
	}
	if model := workerModelTitle(w.model); model != "" {
		s += " · " + line(model)
	}
	return clip(paint(icon, color)+paint(s, th.Muted), width)
}

// workerRows lays out the conversation for the pane's body width; the
// document is rebuilt only when the recording or presentation changed.
func (m *Model) workerRows(w *workerPage, width int) render.DocumentRows {
	th := m.opts.Theme
	if !w.loaded {
		w.head = 0
		return render.PlainRows([]string{paint(m.tr("Reading the Worker session…", "正在读取 Worker 会话…"), th.Muted)})
	}
	if !w.dirty && w.docWidth == width && w.docTheme == th && w.docTools == m.tools {
		return w.rows
	}
	title := cmp.Or(workerModelTitle(w.model), m.tr("Assistant", "助手"))
	// Contracts and the final report read as Markdown, like pi-goui; the
	// recorded items themselves are left unchanged.
	items, actions, preview := workerInputItems(workerReportItems(w.items, th.Language), w.contractOpen, w.inputExpanded, th.Language)
	w.contractPreview = preview
	w.doc = w.cache.Transcript(items, th, render.Options{
		Width: width, AssistantTitle: line(title), ShowToolActivity: w.busy,
		ShowThinking: w.thinking, ExpandTools: w.expanded, Expanded: w.folds, Tools: m.tools,
	})
	w.inputActions = workerInputTargets(&w.doc, actions)
	w.frame = nil
	var lines []string
	var spans []render.ContentSpan // selection skips the cards' frames
	if w.omitted > 0 {
		lines = append(lines, paint(fmt.Sprintf(m.tr("%d earlier items omitted", "已省略较早的 %d 项内容"), w.omitted), th.Muted), "")
	}
	w.head = len(lines)
	if n := w.doc.LineCount(); n > 0 && w.doc.ByteLen() > 0 {
		for _, l := range lines {
			spans = append(spans, render.ContentSpan{End: ansi.StringWidth(l), Content: true})
		}
		lines = append(lines, w.doc.Range(0, n)...)
		for i := range n {
			span, ok := w.doc.Span(i)
			if !ok {
				span = render.ContentSpan{End: ansi.StringWidth(lines[w.head+i]), Content: true}
			}
			spans = append(spans, span)
		}
	} else {
		lines = append(lines, paint(m.tr("No messages yet", "还没有消息"), th.Muted))
	}
	if w.incomplete {
		note := m.tr("Incomplete recording", "记录不完整")
		if w.status != "" {
			note += " · " + line(w.status)
		}
		if w.failed {
			note += " · " + m.workerReasonText(w.reason) + m.tr(" · keeping what was read", " · 保留已读取内容")
		} else if w.reason != "" {
			note += " · " + m.workerReasonText(w.reason)
		}
		lines = append(lines, "")
		lines = append(lines, render.StyledLines(note, th.Warning, width)...)
		if w.errText != "" {
			lines = append(lines, render.StyledLines(render.Clean(w.errText), th.Muted, width)...)
		}
	}
	w.rows = render.RowsWithSpans(lines, spans)
	w.dirty, w.docWidth, w.docTheme, w.docTools = false, width, th, m.tools
	return w.rows
}

// workerToggleThinking / workerToggleTools act on the page only, never on
// the main transcript's state.
func (w *workerPage) toggleThinking() { w.thinking, w.dirty = !w.thinking, true }

func (w *workerPage) toggleTools() {
	w.expanded, w.folds, w.dirty = !w.expanded, map[string]bool{}, true
}

// inputAction is the list toggle at document cell (col, row).
func (w *workerPage) inputAction(col, row int) (string, bool) {
	for _, a := range w.inputActions {
		if a.contains(col, row) {
			return a.Key, true
		}
	}
	return "", false
}

// toggleInput expands or folds one long list.
func (w *workerPage) toggleInput(key string) {
	maputil.Put(&w.inputExpanded, key, !w.inputExpanded[key])
	w.dirty = true
}

// item finds a recorded item by ID (nested inspectors).
func (w *workerPage) item(id string) (view.Item, bool) {
	for i := len(w.items) - 1; i >= 0; i-- {
		if w.items[i].ID == id {
			return w.items[i], true
		}
	}
	return view.Item{}, false
}
