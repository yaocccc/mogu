package tui

import (
	"context"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

// Read-only page tests, after pi-goui hostui.
// transcriptScript answers session.workerTranscript from a list of replies
// and records the params it saw.
type transcriptScript struct {
	mu      sync.Mutex
	replies []func(proto.WorkerTranscriptParams) (any, *proto.Error)
	seen    []proto.WorkerTranscriptParams
}

func (s *transcriptScript) install(d *fakeDaemon) {
	d.on(proto.MethodSessionWorkerTranscript, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.WorkerTranscriptParams](f.Params)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.seen = append(s.seen, p)
		if len(s.replies) == 0 {
			return proto.WorkerTranscript{ID: "rec", Revision: p.Revision, Unchanged: true, Busy: true}, nil
		}
		next := s.replies[0]
		s.replies = s.replies[1:]
		return next(p)
	})
}

func (s *transcriptScript) then(f func(proto.WorkerTranscriptParams) (any, *proto.Error)) *transcriptScript {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replies = append(s.replies, f)
	return s
}

func reply(v proto.WorkerTranscript) func(proto.WorkerTranscriptParams) (any, *proto.Error) {
	return func(proto.WorkerTranscriptParams) (any, *proto.Error) { return v, nil }
}

func unavailable(reason string) func(proto.WorkerTranscriptParams) (any, *proto.Error) {
	return func(proto.WorkerTranscriptParams) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnavailable, Message: "nope", Reason: reason}
	}
}

func childItems(n int) []view.Item {
	items := []view.Item{{ID: "u1", Role: "user", Text: "CHILD_PROMPT", MessageIndex: 1}}
	for i := range n {
		items = append(items, view.Item{ID: "a" + itoa(i), Role: "assistant", Text: "CHILD_REPLY_" + itoa(i), MessageIndex: 2 + i})
	}
	return items
}

// childSession focuses live session "a" showing a tool with two child sessions; its
// call is "call-w", with the card expanded at w×h.
func childSession(t *testing.T, w, h int) (*Model, *fakeDaemon, *tab, *transcriptScript) {
	t.Helper()
	m, d := modelFixture(t)
	script := &transcriptScript{}
	script.install(d)
	m.update(tea.WindowSizeMsg{Width: w, Height: h})
	tb := focusLive(t, m, d, "a")
	item := childTool()
	item.ToolID = "call-w"
	tb.snapshot.Items = []view.Item{{ID: "intro", Role: "user", Text: "MAIN_PROMPT"}, item}
	tb.expanded, tb.follow, tb.offset, tb.dirty = true, false, 0, true
	screen(m)
	return m, d, tb, script
}

// taskRowCell finds a cell of the first child row away from its button.
func taskRowCell(t *testing.T, m *Model) (int, int) {
	t.Helper()
	screen(m)
	for y := 0; y < m.height; y++ {
		x := m.lay.mainX + 4
		if b, ok := m.taskRowAt(x, y); ok && strings.Contains(b.InspectorTask, ":0") {
			return x, y
		}
	}
	t.Fatalf("no task row in\n%s", screen(m))
	return 0, 0
}

func clickDrain(t *testing.T, m *Model, x, y int) {
	t.Helper()
	// A click is a press and a release; text targets act on the release.
	drain(t, m, m.update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: y}))
	drain(t, m, m.update(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: x, Y: y}))
}

func clickTaskRow(t *testing.T, m *Model) {
	t.Helper()
	x, y := taskRowCell(t, m)
	clickDrain(t, m, x, y)
}

func pollPage(t *testing.T, m *Model) {
	t.Helper()
	w := m.pollingPage()
	require.That(t, w != nil, "no active recording")
	require.That(t, m.ensureChildPoll() != nil, "no poll scheduled")
	drain(t, m, m.update(childPollMsg{w.gen}))
}

func TestChildReadDeadlineKeepsConnection(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 40)
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: childItems(1), Busy: true})).
		then(reply(proto.WorkerTranscript{ID: "rec", Revision: 2, Items: childItems(2), Ended: true}))
	clickTaskRow(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	w, conn := m.inspector.child, m.conn
	req := request{method: proto.MethodSessionWorkerTranscript, session: tb.session, tab: tb.id, action: actChild, version: w.gen}
	w.pending = true
	m.update(localFailure{m.generation, req, context.DeadlineExceeded})
	require.That(t, m.conn == conn && !w.pending && !w.done() && w.revision == 1, "timed-out read detached the session")
	pollPage(t, m)
	var p proto.WorkerTranscriptParams
	expect(t, d, proto.MethodSessionWorkerTranscript, &p)
	require.That(t, p.Revision == 1 && w.ended && w.revision == 2 && len(w.items) == 3)
}

func TestHistoryAssistantUsesOnlySource(t *testing.T) {
	m, _, tb, _ := childSession(t, 160, 40)
	tb.snapshot.Meta.Model.Name = "WRONG_CURRENT_MODEL"
	tb.snapshot.Items = []view.Item{{ID: "a", Role: "assistant", SegmentID: "s2", Source: "cx", Text: "OLD_ANSWER"}}
	tb.dirty = true
	screen(m)
	text := ansi.Strip(tb.doc.FullText())
	require.That(t, strings.Contains(text, "cx") && strings.Contains(text, "OLD_ANSWER") && !strings.Contains(text, "WRONG_CURRENT_MODEL"), text)
}

func TestChildPageBindingFence(t *testing.T) {
	m, d, tb, s := childSession(t, 160, 40)
	tb.epoch = 7
	s.then(reply(proto.WorkerTranscript{Revision: 1, Busy: true}))
	clickTaskRow(t, m)
	for i := 0; i < 2; i++ {
		if i > 0 {
			pollPage(t, m)
		}
		var p proto.WorkerTranscriptParams
		expect(t, d, proto.MethodSessionWorkerTranscript, &p)
		require.Thatf(t, p.BindingEpoch != nil && *p.BindingEpoch == 7, "poll epoch: %+v", p)
	}
	w := m.inspector.child
	w.pending = true
	tb.epoch++
	m.childReady(request{version: w.gen, session: w.session}, proto.WorkerTranscript{Revision: 99})
	require.That(t, w.halted && w.revision != 99 && m.requestChild(w) == nil, "late reply or poll crossed binding")
	noRequest(t, d)
}

func TestChildPageLiveFollowAndBack(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 40)
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: childItems(1), Model: "test/fixture-child", Busy: true}))
	tb.editor.SetValue("main draft")
	mainOffset := tb.offset
	x, y := taskRowCell(t, m)
	require.That(t, m.pointerShapeAt(x, y) == pointerHand, "task row is not a pointer target")
	clickDrain(t, m, x, y)
	var p proto.WorkerTranscriptParams
	expect(t, d, proto.MethodSessionWorkerTranscript, &p)
	require.Thatf(t, p.Session == "a" && p.ToolID == "call-w" && p.Task != nil && *p.Task == 0 && p.Revision == 0 && p.ID == "", "params %+v", p)
	mustContain(t, m, "只读 · Port cards", "CHILD_PROMPT", "CHILD_REPLY_0", "fixture-child")
	mustNotContain(t, m, "简要详情", "实时 · 只读")
	replyX, _ := cellOf(t, m, "CHILD_REPLY_0")
	require.That(t, replyX == m.lay.detailX+2, "reply should start one cell after the divider")

	// The recording grows; the next read carries the revision.
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 2, Items: childItems(30), Model: "test/fixture-child", Busy: true}))
	pollPage(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, &p)
	require.Thatf(t, p.Revision == 1, "revision %d", p.Revision)
	// It follows the end while live.
	mustContain(t, m, "CHILD_REPLY_29")
	// Scrolling up stops following; new records do not pull it down.
	left, _ := m.inspectorBounds()
	wheelAt(m, left+4, 10, false)
	before := m.inspector.offset
	require.That(t, !m.inspector.child.follow, "scrolling up did not pause following")
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 3, Items: childItems(31), Model: "test/fixture-child", Busy: true}))
	pollPage(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	screen(m)
	require.Thatf(t, m.inspector.offset == before, "followed while scrolled up: %d -> %d", before, m.inspector.offset)
	// Unchanged keeps the items.
	pollPage(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, &p)
	require.Thatf(t, p.Revision == 3 && len(m.inspector.child.items) == 32, "unchanged: %+v %d", p, len(m.inspector.child.items))
	// Esc goes back to the main session as it was.
	press(t, m, key(tea.KeyEscape))
	require.Thatf(t, !m.inspectorOpen() && tb.editor.Value() == "main draft" && tb.offset == mainOffset, "back: open=%v draft=%q offset=%d", m.inspectorOpen(), tb.editor.Value(), tb.offset)
	mustContain(t, m, "MAIN_PROMPT")
	// A closed page stops polling and drops its late reply.
	require.That(t, m.ensureChildPoll() == nil, "closed page still polls")
}

func TestChildPageEndedStopsAndDropsLateReplies(t *testing.T) {
	m, d, _, script := childSession(t, 160, 40)
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: childItems(1), Busy: true}))
	x, y := taskRowCell(t, m)
	clickDrain(t, m, x, y)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	first := m.inspector.child
	// A reply for an older page (reopened since) is dropped.
	press(t, m, key(tea.KeyEscape))
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 5, Items: childItems(2), Busy: false, Ended: true, Status: "completed"}))
	clickDrain(t, m, x, y)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	require.That(t, m.inspector.child != first, "page not replaced")
	stale := client.Message{Frame: proto.Frame{Result: raw(proto.WorkerTranscript{ID: "rec", Revision: 9, Items: []view.Item{{ID: "x", Role: "assistant", Text: "STALE"}}})},
		Tag: request{method: proto.MethodSessionWorkerTranscript, session: "a", tab: m.cur.id, action: actChild, version: first.gen}}
	drain(t, m, m.receive(stale))
	mustNotContain(t, m, "STALE")
	mustContain(t, m, "CHILD_REPLY_1")
	mustNotContain(t, m, "实时", "只读 · completed")
	// Ended: no more reads.
	require.That(t, m.ensureChildPoll() == nil, "ended page still polls")
	drain(t, m, m.update(childPollMsg{m.inspector.child.gen}))
	noRequest(t, d)
}

func TestChildPageFallbackReasons(t *testing.T) {
	for _, c := range []struct {
		name   string
		answer func(proto.WorkerTranscriptParams) (any, *proto.Error)
		en, zh string
	}{
		{"missing", unavailable(proto.WorkerTranscriptMissing), "The recording file is missing or was cleaned up", "记录文件不存在或已清理"},
		{"not_live", unavailable(proto.WorkerTranscriptNotLive), "Recording requires a running parent session", "只有父会话运行时才能读取记录"},
		{"unsupported", unavailable(proto.WorkerTranscriptUnsupported), "Session recording unavailable", "会话记录不可用"},
		{"not_recorded", unavailable(proto.WorkerTranscriptNotRecorded), "No session recording was saved", "未保存会话记录"},
		{"denied", unavailable(proto.WorkerTranscriptDenied), "No permission to read the recording", "无权读取会话记录"},
		{"invalid", unavailable(proto.WorkerTranscriptInvalid), "The recording is invalid", "会话记录格式无效"},
		{"failed", unavailable(proto.WorkerTranscriptFailed), "Reading the recording failed", "会话记录读取失败"},
		{"old daemon", func(proto.WorkerTranscriptParams) (any, *proto.Error) {
			return nil, &proto.Error{Code: proto.CodeUnknownMethod, Message: "unknown method"}
		}, "This daemon cannot read session recordings", "当前 daemon 不支持读取会话记录"},
		{"undeclared", func(proto.WorkerTranscriptParams) (any, *proto.Error) {
			return nil, &proto.Error{Code: proto.CodeNotFound, Message: "unknown recording"}
		}, "The session no longer lists this recording", "会话中找不到该记录"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, d, tb, script := childSession(t, 160, 40)
			script.then(c.answer)
			clickTaskRow(t, m)
			expect(t, d, proto.MethodSessionWorkerTranscript, nil)
			mustContain(t, m, "简要详情 · Port cards", c.zh, "Cards ported")
			m.setLanguage(i18n.English)
			mustContain(t, m, "Brief details · Port cards", c.en)
			require.That(t, m.ensureChildPoll() == nil, "fallback still polls")
			// A not_found for the recording never drops the session.
			require.That(t, m.byHandle("a") == tb && m.inspectorOpen(), "tab or page lost")
		})
	}
}

func TestChildPageIncompleteAndOmitted(t *testing.T) {
	m, d, _, script := childSession(t, 160, 40)
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: childItems(1), Omitted: 12, Ended: true,
		Status: "failed", Incomplete: true, Error: "WORKER_CHILD_CRASHED"}))
	clickTaskRow(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	wheelAt(m, m.lay.detailX+4, 10, false)
	wheelAt(m, m.lay.detailX+4, 10, false)
	mustContain(t, m, "已省略较早的 12 项内容", "记录不完整 · failed", "WORKER_CHILD_CRASHED")
	m.setLanguage(i18n.English)
	mustContain(t, m, "12 earlier items omitted", "Incomplete recording · failed", "WORKER_CHILD_CRASHED")

	// A failed read after content keeps what was shown.
	m2, d2, _, script2 := childSession(t, 160, 40)
	script2.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: childItems(1), Busy: true})).then(unavailable(proto.WorkerTranscriptFailed))
	clickTaskRow(t, m2)
	expect(t, d2, proto.MethodSessionWorkerTranscript, nil)
	pollPage(t, m2)
	expect(t, d2, proto.MethodSessionWorkerTranscript, nil)
	mustContain(t, m2, "CHILD_REPLY_0", "会话记录读取失败 · 保留已读取内容")
	require.That(t, m2.ensureChildPoll() == nil, "failed page still polls")
}

func paneToolButton(t *testing.T, m *Model) hitRect {
	t.Helper()
	screen(m)
	left, _ := m.inspectorBounds()
	for yy := 2; yy < m.height-2; yy++ {
		for xx := left; xx < m.width; xx++ {
			if _, rect, ok := m.paneInspectBlock(xx, yy); ok {
				return rect
			}
		}
	}
	t.Fatalf("no button in the recording\n%s", screen(m))
	return hitRect{}
}

// Ctrl+O and Alt+H act on the recording under the pointer; a tool card in
// it opens a nested page that returns with Esc.
func TestChildPageTogglesAndNested(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 40)
	items := append(childItems(1), view.Item{ID: "w1", Role: "tool", ToolName: "write", MessageIndex: 3, HasResult: true, Text: "Wrote file",
		Arguments: raw(map[string]string{"path": "/tmp/child.go", "content": "package child\n"})})
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: items, Ended: true, Status: "completed"}))
	clickTaskRow(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	w := m.inspector.child
	mainExpanded, mainThinking, pageThinking := tb.expanded, tb.thinking, w.thinking
	screen(m)
	left, _ := m.inspectorBounds()
	move(m, left+4, 5)
	press(t, m, key('o', tea.ModCtrl), key('h', tea.ModAlt))
	require.Thatf(t, w.expanded && w.thinking != pageThinking && tb.expanded == mainExpanded && tb.thinking == mainThinking, "toggles: page %v/%v main %v/%v", w.expanded, w.thinking, tb.expanded, tb.thinking)
	// The expanded write card shows its button in the pane.
	target := paneToolButton(t, m)
	move(m, target.x, target.y)
	require.That(t, m.pointerShapeAt(target.x, target.y) == pointerHand && strings.Contains(screen(m), m.toolInspectButton()), "pane button not shown")
	clickCell(m, target.x, target.y)
	mustContain(t, m, "← 返回 · ", "/tmp/child.go")
	backX, _ := m.inspectorContentBounds()
	require.That(t, m.pointerShapeAt(backX, 0) == pointerHand, "back label is not a target")
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "只读 · Port cards")
	clickCell(m, target.x, target.y)
	clickCell(m, backX, 0)
	mustContain(t, m, "只读 · Port cards")
	press(t, m, key(tea.KeyEscape))
	require.That(t, !m.inspectorOpen(), "still open")
}

// Below 60 columns the recording fills the screen and typing never reaches
// the main session's editor.
func TestChildPageFullscreenNeverSends(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 40)
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: childItems(1), Busy: true}))
	clickTaskRow(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	m.update(tea.WindowSizeMsg{Width: 50, Height: 24})
	require.That(t, m.inspectorFullscreen(), "not full screen")
	mustContain(t, m, "CHILD_PROMPT")
	typeText(t, m, "hi")
	press(t, m, key(tea.KeyEnter))
	noRequest(t, d)
	require.Thatf(t, tb.editor.Value() == "", "typed into the hidden editor: %q", tb.editor.Value())
	checkGeometry(t, m, 50, 24)
	checkGeometry(t, m, 40, 12)
}

// Two clients in one process keep their own pages.
func TestChildPagePerModel(t *testing.T) {
	m1, d1, _, s1 := childSession(t, 160, 40)
	m2, d2, _, s2 := childSession(t, 160, 40)
	s1.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: childItems(1), Busy: true}))
	s2.then(unavailable(proto.WorkerTranscriptMissing))
	x, y := taskRowCell(t, m1)
	clickDrain(t, m1, x, y)
	expect(t, d1, proto.MethodSessionWorkerTranscript, nil)
	clickDrain(t, m2, x, y)
	expect(t, d2, proto.MethodSessionWorkerTranscript, nil)
	mustContain(t, m1, "CHILD_PROMPT")
	mustNotContain(t, m1, "简要详情")
	mustContain(t, m2, "简要详情")
}

func TestChildPageKeepsPlainMessages(t *testing.T) {
	m, d, _, script := childSession(t, 160, 40)
	// Even a prompt and final report matching an old formatter's input are data.
	items := []view.Item{
		{ID: "u1", Role: "user", Text: `仅执行当前任务契约；历史上下文不扩大权限，未列出的可选字段为空。
{"mode":"implement","objective":"Keep me","allowedPaths":["a.go"]}
最终仅返回 JSON；格式：
{"status":"completed"}`, MessageIndex: 1},
		{ID: "a1", Role: "assistant", Text: `{"status":"completed","summary":["done"],"risks":["risk"]}`, MessageIndex: 2}}

	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: items, Ended: true}))
	clickTaskRow(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	mustContain(t, m, `"objective"`, `"allowedPaths"`, `"summary"`, `"risks"`)
	mustNotContain(t, m, "› 任务契约", "Task contract")
	require.That(t, m.inspector.child.items[0].Text == items[0].Text && m.inspector.child.items[1].Text == items[1].Text, "recording rewritten")
}
