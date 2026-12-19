package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// Read-only child recordings, adapted from pi-goui's hostui inspector.
// Only the explicit recording control of a named view can start a read.

const (
	actChild       = "child"
	childPollEvery = 500 * time.Millisecond

	// Fallback reasons besides the proto.WorkerTranscript* values.
	childOldDaemon = "old_daemon"
	childUnknown   = "not_found" // the daemon does not know this task's recording
)

type childPollMsg struct{ gen uint64 }

type childPage struct {
	open    *view.DisplayOpen
	intro   render.DisplayPage
	gen     uint64 // unique per Model; tags requests and poll ticks
	tab     int
	session string
	toolID  string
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

	flat               bool
	thinking, expanded bool
	folds              map[string]bool
	follow             bool

	log        []cachedLogEntry
	logTargets []render.Block // local folds only
	logSecond  int64
	cache      render.TranscriptCache
	doc        render.Document
	rows       render.DocumentRows
	head       int // rows before the recording (intro and omission notice)
	dirty      bool
	docWidth   int
	docTheme   config.Theme

	// The result frame under the inspect button (inspector.go).
	frame  *render.Block
	bottom int
}

// done: nothing more will be read.
func (w *childPage) done() bool { return w.ended || w.fallback != "" || w.halted || w.failed }

// conversation: the page shows the recording, not the brief fallback.
func (w *childPage) conversation() bool { return w != nil && w.fallback == "" }

func (m *Model) newChildPage(t *tab, item view.Item, open *view.DisplayOpen) *childPage {
	if t.session == "" || !render.IsTool(item.Role) || item.ToolID == "" || item.DeferredBytes > 0 && !deferredCard(&item) {
		return nil
	}
	if open == nil || open.Kind != "subsession" || open.Task < 0 {
		return nil
	}
	m.childGen++
	w := &childPage{open: open, gen: m.childGen, tab: t.id, session: t.session, toolID: item.ToolID, connGen: m.generation, epoch: t.epoch,
		flat: open.CollapseTools, thinking: open.CollapseTools || t.thinking,
		folds: map[string]bool{}, follow: true, dirty: true}
	// An explicit archive entry can still show its saved brief locally.
	if item.SegmentID != "" || item.Source != "" && item.Source != t.meta().Source {
		w.fallback = proto.WorkerTranscriptNotLive
	}
	return w
}

// childPages visits the open inspector and its parents, innermost first.
func (m *Model) childPages(yield func(*childPage) bool) {
	for p := &m.inspector; p != nil; p = p.parent {
		if p.child != nil && !yield(p.child) {
			return
		}
	}
}

func (m *Model) childPageByGen(gen uint64) *childPage {
	for w := range m.childPages {
		if w.gen == gen {
			return w
		}
	}
	return nil
}

// pollingPage is the page that still reads: the open one or a parent
// behind a nested inspector.
func (m *Model) pollingPage() *childPage {
	if !m.inspectorOpen() {
		return nil
	}
	for w := range m.childPages {
		if !w.done() {
			return w
		}
	}
	return nil
}

// childCurrent fences both outbound polls and late replies to the original writer.
func (m *Model) childCurrent(w *childPage) bool {
	t := m.byID(w.tab)
	p := m.namedPane()
	if t == nil || !t.ready || t.session != w.session || t.epoch != w.epoch || m.generation != w.connGen ||
		p == nil || !m.authorizedRecording(p) || p.named.recording.Task != w.open.Task ||
		p.named.segment != "" || p.named.source != "" && p.named.source != t.meta().Source {
		w.halted, w.dirty = true, true
		return false
	}
	return true
}

// requestChild asks for what changed since the page's revision.
func (m *Model) requestChild(w *childPage) tea.Cmd {
	if w == nil || w.pending || w.done() || m.conn == nil || !m.childCurrent(w) {
		return nil
	}
	w.pending = true
	task := w.open.Task
	return m.call(request{method: proto.MethodSessionWorkerTranscript, session: w.session, tab: w.tab, action: actChild, version: w.gen},
		proto.WorkerTranscriptParams{Session: w.session, ToolID: w.toolID, Task: &task, Revision: w.revision, BindingEpoch: &w.epoch})
}

// ensureChildPoll schedules the next read of a live page (Update).
func (m *Model) ensureChildPoll() tea.Cmd {
	w := m.pollingPage()
	if w == nil || w.ticking || w.pending {
		return nil
	}
	w.ticking = true
	gen := w.gen
	return tea.Tick(childPollEvery, func(time.Time) tea.Msg { return childPollMsg{gen} })
}

func (m *Model) childPoll(v childPollMsg) tea.Cmd {
	w := m.childPageByGen(v.gen)
	if w == nil {
		return nil // the page closed: polling stops
	}
	w.ticking = false
	return m.requestChild(w)
}

// Retire the request and the scheduled tick together. A delayed tick
// must not become valid again once the new grant resumes this same page.
func (m *Model) pauseChildReads() {
	for w := range m.childPages {
		m.childGen++
		w.gen = m.childGen
		w.pending, w.ticking, w.halted, w.dirty = false, false, true, true
	}
}

func (m *Model) childDisconnected() {
	m.toolFocus = toolCardFocus{}
	if p := m.namedPane(); p != nil {
		n := p.named
		n.pending, n.timer, n.reconnect = 0, 0, true
		n.display, n.recording, n.target = nil, nil, ""
	}
	m.pauseChildReads()
}

// Only the pending read of the original page and writer may settle.
func (m *Model) settleChild(r request) *childPage {
	w := m.childPageByGen(r.version)
	if w == nil || r.session != w.session || !w.pending {
		return nil
	}
	w.pending = false
	if !m.childCurrent(w) || w.done() {
		return nil
	}
	return w
}

// childReady applies a reply; replies for a closed or replaced page drop.
func (m *Model) childReady(r request, v proto.WorkerTranscript) {
	w := m.settleChild(r)
	if w == nil {
		return
	}
	if v.Unchanged {
		if w.busy != v.Busy || w.ended != v.Ended {
			w.busy, w.ended, w.dirty = v.Busy, v.Ended, true
		}
		return
	}
	// Open an already finished log at its beginning. A live log follows
	// the last update through completion unless the reader scrolled up.
	if w.flat && !w.loaded && v.Ended {
		w.follow = false
	}
	// Older recordings may lack IDs. Keep local message folds distinct
	// even when a later poll drops the beginning of the recording.
	for i := range v.Items {
		if item := &v.Items[i]; item.ID == "" && render.HasMessageDetail(*item) {
			item.ID = fmt.Sprintf("message:#%d", v.Omitted+i)
		}
	}
	w.loaded, w.dirty = true, true
	w.revision, w.items, w.omitted, w.model = v.Revision, v.Items, v.Omitted, v.Model
	w.busy, w.ended, w.status = v.Busy, v.Ended, v.Status
	w.incomplete, w.reason, w.errText = v.Incomplete, v.Reason, v.Error
}

// childFailed falls back to the brief page, or keeps what was shown.
func (m *Model) childFailed(r request, e *proto.Error) {
	w := m.settleChild(r)
	if w == nil {
		return
	}
	reason := e.Reason
	switch {
	case e.Code == proto.CodeUnknownMethod:
		reason = childOldDaemon
	case e.Code == proto.CodeNotFound:
		reason = childUnknown
	case reason == "":
		reason = proto.WorkerTranscriptFailed
	}
	if w.loaded && len(w.items) > 0 {
		w.failed, w.incomplete, w.reason, w.errText, w.busy, w.dirty = true, true, reason, "", false, true
		return
	}
	w.fallback, w.dirty = reason, true
}

var childReasons = map[string]text{
	proto.WorkerTranscriptNotLive:     {"Recording requires a running parent session", "只有父会话运行时才能读取记录"},
	proto.WorkerTranscriptUnsupported: {"Session recording unavailable", "会话记录不可用"},
	proto.WorkerTranscriptNotRecorded: {"No session recording was saved", "未保存会话记录"},
	proto.WorkerTranscriptMissing:     {"The recording file is missing or was cleaned up", "记录文件不存在或已清理"},
	proto.WorkerTranscriptDenied:      {"No permission to read the recording", "无权读取会话记录"},
	proto.WorkerTranscriptInvalid:     {"The recording is invalid", "会话记录格式无效"},
	childOldDaemon:                    {"This daemon cannot read session recordings", "当前 daemon 不支持读取会话记录"},
	childUnknown:                      {"The session no longer lists this recording", "会话中找不到该记录"},
}

// childReasonText explains a reason code in the UI language.
func (m *Model) childReasonText(reason string) string {
	if message, ok := childReasons[reason]; ok {
		return m.say(message)
	}
	return m.tr("Reading the recording failed", "会话记录读取失败")
}

func (m *Model) childIncompleteNote(w *childPage) string {
	note := m.tr("Incomplete recording", "记录不完整")
	if w.status != "" {
		note += " · " + line(w.status)
	}
	if w.failed {
		note += " · " + m.childReasonText(w.reason) + m.tr(" · keeping what was read", " · 保留已读取内容")
	} else if w.reason != "" {
		note += " · " + m.childReasonText(w.reason)
	}
	return note
}

// childModelTitle is the task model without its provider, as pi-goui
// titles assistant bubbles with the model ID.
func childModelTitle(model string) string {
	if _, id, ok := strings.Cut(model, "/"); ok && id != "" {
		return id
	}
	return model
}

// A missing or partial recording needs the full task brief. DisplayIntro
// keeps its sections interactive without enabling further child requests.
func (w *childPage) introBlocks() []view.DisplayBlock {
	open := w.open
	if len(open.Header) == 0 {
		return open.Intro
	}
	return slices.Concat(open.Header, open.Intro)
}

// childRows lays out the conversation for the pane's body width; the
// document is rebuilt only when the recording or presentation changed.
func (m *Model) childRows(w *childPage, width int, introFolds map[string]bool) render.DocumentRows {
	th := m.opts.Theme
	// Keep the recording and its nested tool targets on the same plain layout.
	th.MessageStyle = config.MessageStylePane
	if !w.loaded {
		w.intro = render.DisplayIntro(w.introBlocks(), th, width, introFolds)
		w.head = len(w.intro.Lines)
		return render.PlainRows(append(w.intro.Lines, paint(m.tr("Reading session…", "正在读取会话…"), th.Muted)))
	}
	if !w.dirty && w.docWidth == width && w.docTheme == th &&
		(w.intro.LiveSecond == 0 || w.intro.LiveSecond == time.Now().Unix()) &&
		(w.doc.LiveSecond == 0 || w.doc.LiveSecond == time.Now().Unix()) {
		return w.rows
	}
	title := cmp.Or(childModelTitle(w.model), m.tr("Assistant", "助手"))
	w.intro = render.DisplayIntro(w.introBlocks(), th, width, introFolds)
	w.doc = w.cache.Transcript(w.items, th, render.Options{
		Width: width, AssistantTitle: line(title), ShowToolActivity: w.busy, ProjectMessages: true,
		ShowThinking: w.thinking, ExpandTools: w.expanded, Expanded: w.folds,
	})
	w.frame = nil
	lines := w.intro.Lines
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
		note := m.childIncompleteNote(w)
		lines = append(lines, "")
		lines = append(lines, render.StyledLines(note, th.Warning, width)...)
		if w.errText != "" {
			lines = append(lines, render.StyledLines(render.Clean(w.errText), th.Muted, width)...)
		}
	}
	w.rows = render.RowsWithSpans(lines, spans)
	w.dirty, w.docWidth, w.docTheme = false, width, th
	return w.rows
}

// Toggles affect only this page, never the main transcript.
func (w *childPage) toggleThinking() { w.thinking, w.dirty = !w.thinking, true }

func (w *childPage) toggleTools() {
	w.expanded, w.folds, w.dirty = !w.expanded, map[string]bool{}, true
}

// item finds a recorded item by ID (nested inspectors).
func (w *childPage) item(id string) (view.Item, bool) {
	for i := len(w.items) - 1; i >= 0; i-- {
		if w.items[i].ID == id {
			return w.items[i], true
		}
	}
	return view.Item{}, false
}
