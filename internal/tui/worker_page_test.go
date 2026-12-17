package tui

import (
	"context"
	"encoding/json"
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

// Worker task pages read the task's own conversation through
// session.workerTranscript (worker_page.go), after pi-goui's hostui
// WorkerSession.

// transcriptScript answers session.workerTranscript from a list of replies
// and records the params it saw.
type transcriptScript struct {
	mu      sync.Mutex
	replies []func(proto.WorkerTranscriptParams) (any, *proto.Error)
	seen    []proto.WorkerTranscriptParams
}

func (s *transcriptScript) install(d *fakeDaemon) {
	d.on(proto.MethodSessionWorkerTranscript, func(f proto.Frame) (any, *proto.Error) {
		var p proto.WorkerTranscriptParams
		_ = json.Unmarshal(f.Params, &p)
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

// workerSession focuses live session "a" showing a Worker batch whose tool
// call is "call-w", with the card expanded at w×h.
func workerSession(t *testing.T, w, h int) (*Model, *fakeDaemon, *tab, *transcriptScript) {
	t.Helper()
	m, d := modelFixture(t)
	script := &transcriptScript{}
	script.install(d)
	m.update(tea.WindowSizeMsg{Width: w, Height: h})
	tb := focusLive(t, m, d, "a")
	item := workerTool()
	item.ToolID = "call-w"
	tb.snapshot.Items = []view.Item{{ID: "intro", Role: "user", Text: "MAIN_PROMPT"}, item}
	tb.expanded, tb.follow, tb.offset, tb.dirty = true, false, 0, true
	screen(m)
	return m, d, tb, script
}

// taskRowCell finds a cell of the first Worker task row away from its button.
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

func pollPage(t *testing.T, m *Model) {
	t.Helper()
	w := m.inspector.worker
	require.That(t, w != nil, "no Worker page")
	require.That(t, m.ensureWorkerPoll() != nil, "no poll scheduled")
	drain(t, m, m.update(workerPollMsg{w.gen}))
}

func TestWorkerReadDeadlineKeepsConnection(t *testing.T) {
	m, d, tb, script := workerSession(t, 160, 40)
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: childItems(1), Busy: true})).
		then(reply(proto.WorkerTranscript{ID: "rec", Revision: 2, Items: childItems(2), Ended: true}))
	x, y := taskRowCell(t, m)
	clickDrain(t, m, x, y)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	w, conn := m.inspector.worker, m.conn
	req := request{method: proto.MethodSessionWorkerTranscript, session: tb.session, tab: tb.id, action: actWorker, version: w.gen}
	w.pending = true
	m.update(localFailure{m.generation, req, context.DeadlineExceeded})
	require.That(t, m.conn == conn && !w.pending && !w.done() && w.revision == 1, "timed-out read detached the session")
	pollPage(t, m)
	var p proto.WorkerTranscriptParams
	expect(t, d, proto.MethodSessionWorkerTranscript, &p)
	require.That(t, p.Revision == 1 && w.ended && w.revision == 2 && len(w.items) == 3)
}

func TestHistoryAssistantUsesOnlySource(t *testing.T) {
	m, _, tb, _ := workerSession(t, 160, 40)
	tb.snapshot.Meta.Model.Name = "WRONG_CURRENT_MODEL"
	tb.snapshot.Items = []view.Item{{ID: "a", Role: "assistant", SegmentID: "s2", Source: "cx", Text: "OLD_ANSWER"}}
	tb.dirty = true
	screen(m)
	text := ansi.Strip(tb.doc.FullText())
	require.That(t, strings.Contains(text, "cx") && strings.Contains(text, "OLD_ANSWER") && !strings.Contains(text, "WRONG_CURRENT_MODEL"), text)
}

func TestWorkerPageBindingFence(t *testing.T) {
	m, d, tb, s := workerSession(t, 160, 40)
	tb.epoch = 7
	s.then(reply(proto.WorkerTranscript{Revision: 1, Busy: true}))
	x, y := taskRowCell(t, m)
	clickDrain(t, m, x, y)
	for i := 0; i < 2; i++ {
		if i > 0 {
			pollPage(t, m)
		}
		var p proto.WorkerTranscriptParams
		expect(t, d, proto.MethodSessionWorkerTranscript, &p)
		require.Thatf(t, p.BindingEpoch != nil && *p.BindingEpoch == 7, "poll epoch: %+v", p)
	}
	w := m.inspector.worker
	w.pending = true
	tb.epoch++
	m.workerReady(request{version: w.gen, session: w.session}, proto.WorkerTranscript{Revision: 99})
	require.That(t, w.halted && w.revision != 99 && m.requestWorker(w) == nil, "late reply or poll crossed binding")
	noRequest(t, d)
}

func TestWorkerPageLiveFollowAndBack(t *testing.T) {
	m, d, tb, script := workerSession(t, 160, 40)
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: childItems(1), Model: "test/fixture-worker", Busy: true}))
	tb.editor.SetValue("main draft")
	mainOffset := tb.offset
	x, y := taskRowCell(t, m)
	require.That(t, m.pointerShapeAt(x, y) == pointerHand, "task row is not a pointer target")
	clickDrain(t, m, x, y)
	var p proto.WorkerTranscriptParams
	expect(t, d, proto.MethodSessionWorkerTranscript, &p)
	require.Thatf(t, p.Session == "a" && p.ToolID == "call-w" && p.Task != nil && *p.Task == 0 && p.Revision == 0 && p.ID == "", "params %+v", p)
	mustContain(t, m, "只读 · Port cards", "CHILD_PROMPT", "CHILD_REPLY_0", "fixture-worker")
	mustNotContain(t, m, "简要详情", "实时 · 只读")
	replyX, _, found := findText(m, "CHILD_REPLY_0")
	require.That(t, found && replyX == m.lay.detailX+2, "reply should start one cell after the divider")

	// The recording grows; the next read carries the revision.
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 2, Items: childItems(30), Model: "test/fixture-worker", Busy: true}))
	pollPage(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, &p)
	require.Thatf(t, p.Revision == 1, "revision %d", p.Revision)
	// It follows the end while live.
	mustContain(t, m, "CHILD_REPLY_29")
	// Scrolling up stops following; new records do not pull it down.
	left, _ := m.inspectorBounds()
	wheelAt(m, left+4, 10, false)
	before := m.inspector.offset
	require.That(t, !m.inspector.worker.follow, "scrolling up did not pause following")
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 3, Items: childItems(31), Model: "test/fixture-worker", Busy: true}))
	pollPage(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	screen(m)
	if m.inspector.offset != before {
		t.Fatalf("followed while scrolled up: %d -> %d", before, m.inspector.offset)
	}
	// Unchanged keeps the items.
	pollPage(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, &p)
	if p.Revision != 3 || len(m.inspector.worker.items) != 32 {
		t.Fatalf("unchanged: %+v %d", p, len(m.inspector.worker.items))
	}
	// Esc goes back to the main session as it was.
	press(t, m, key(tea.KeyEscape))
	if m.inspectorOpen() || tb.editor.Value() != "main draft" || tb.offset != mainOffset {
		t.Fatalf("back: open=%v draft=%q offset=%d", m.inspectorOpen(), tb.editor.Value(), tb.offset)
	}
	mustContain(t, m, "MAIN_PROMPT")
	// A closed page stops polling and drops its late reply.
	require.That(t, m.ensureWorkerPoll() == nil, "closed page still polls")
}

func TestWorkerPageEndedStopsAndDropsLateReplies(t *testing.T) {
	m, d, _, script := workerSession(t, 160, 40)
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: childItems(1), Busy: true}))
	x, y := taskRowCell(t, m)
	clickDrain(t, m, x, y)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	first := m.inspector.worker
	// A reply for an older page (reopened since) is dropped.
	press(t, m, key(tea.KeyEscape))
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 5, Items: childItems(2), Busy: false, Ended: true, Status: "completed"}))
	clickDrain(t, m, x, y)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	require.That(t, m.inspector.worker != first, "page not replaced")
	stale := client.Message{Frame: proto.Frame{Result: raw(proto.WorkerTranscript{ID: "rec", Revision: 9, Items: []view.Item{{ID: "x", Role: "assistant", Text: "STALE"}}})},
		Tag: request{method: proto.MethodSessionWorkerTranscript, session: "a", tab: m.cur.id, action: actWorker, version: first.gen}}
	drain(t, m, m.receive(stale))
	mustNotContain(t, m, "STALE")
	mustContain(t, m, "CHILD_REPLY_1")
	mustNotContain(t, m, "实时", "只读 · completed")
	// Ended: no more reads.
	require.That(t, m.ensureWorkerPoll() == nil, "ended page still polls")
	drain(t, m, m.update(workerPollMsg{m.inspector.worker.gen}))
	noRequest(t, d)
}

func TestWorkerPageFallbackReasons(t *testing.T) {
	for _, c := range []struct {
		name   string
		answer func(proto.WorkerTranscriptParams) (any, *proto.Error)
		en, zh string
	}{
		{"missing", unavailable(proto.WorkerTranscriptMissing), "The recording file is missing or was cleaned up", "记录文件不存在或已清理"},
		{"not_live", unavailable(proto.WorkerTranscriptNotLive), "Pi is not running for this session", "该会话的 Pi 未运行"},
		{"unsupported", unavailable(proto.WorkerTranscriptUnsupported), "Reading Worker sessions is unavailable", "Worker 会话读取能力不可用"},
		{"not_recorded", unavailable(proto.WorkerTranscriptNotRecorded), "This task saved no session recording", "该任务未保存会话记录"},
		{"denied", unavailable(proto.WorkerTranscriptDenied), "No permission to read the recording", "无权读取会话记录"},
		{"invalid", unavailable(proto.WorkerTranscriptInvalid), "The recording is invalid", "会话记录格式无效"},
		{"failed", unavailable(proto.WorkerTranscriptFailed), "Reading the recording failed", "会话记录读取失败"},
		{"old daemon", func(proto.WorkerTranscriptParams) (any, *proto.Error) {
			return nil, &proto.Error{Code: proto.CodeUnknownMethod, Message: "unknown method"}
		}, "This daemon cannot read Worker sessions", "当前 daemon 不支持读取 Worker 会话"},
		{"undeclared", func(proto.WorkerTranscriptParams) (any, *proto.Error) {
			return nil, &proto.Error{Code: proto.CodeNotFound, Message: "unknown Worker transcript"}
		}, "The session no longer lists this task's recording", "会话中找不到该任务的记录"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, d, tb, script := workerSession(t, 160, 40)
			script.then(c.answer)
			x, y := taskRowCell(t, m)
			clickDrain(t, m, x, y)
			expect(t, d, proto.MethodSessionWorkerTranscript, nil)
			mustContain(t, m, "简要详情 · Port cards", c.zh, "Cards ported")
			m.setLanguage(i18n.English)
			mustContain(t, m, "Brief details · Port cards", c.en)
			require.That(t, m.ensureWorkerPoll() == nil, "fallback still polls")
			// A not_found for the recording never drops the session.
			require.That(t, m.byHandle("a") == tb && m.inspectorOpen(), "tab or page lost")
		})
	}
}

func TestWorkerPageIncompleteAndOmitted(t *testing.T) {
	m, d, _, script := workerSession(t, 160, 40)
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: childItems(1), Omitted: 12, Ended: true,
		Status: "failed", Incomplete: true, Error: "WORKER_CHILD_CRASHED"}))
	x, y := taskRowCell(t, m)
	clickDrain(t, m, x, y)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	wheelAt(m, m.lay.detailX+4, 10, false)
	wheelAt(m, m.lay.detailX+4, 10, false)
	mustContain(t, m, "已省略较早的 12 项内容", "记录不完整 · failed", "WORKER_CHILD_CRASHED")
	m.setLanguage(i18n.English)
	mustContain(t, m, "12 earlier items omitted", "Incomplete recording · failed", "WORKER_CHILD_CRASHED")

	// A failed read after content keeps what was shown.
	m2, d2, _, script2 := workerSession(t, 160, 40)
	script2.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: childItems(1), Busy: true})).then(unavailable(proto.WorkerTranscriptFailed))
	x, y = taskRowCell(t, m2)
	clickDrain(t, m2, x, y)
	expect(t, d2, proto.MethodSessionWorkerTranscript, nil)
	pollPage(t, m2)
	expect(t, d2, proto.MethodSessionWorkerTranscript, nil)
	mustContain(t, m2, "CHILD_REPLY_0", "会话记录读取失败 · 保留已读取内容")
	require.That(t, m2.ensureWorkerPoll() == nil, "failed page still polls")
}

// Ctrl+O and Alt+H act on the recording under the pointer; a tool card in
// it opens a nested page that returns with Esc.
func TestWorkerPageTogglesAndNested(t *testing.T) {
	m, d, tb, script := workerSession(t, 160, 40)
	items := append(childItems(1), view.Item{ID: "w1", Role: "tool", ToolName: "write", MessageIndex: 3, HasResult: true, Text: "Wrote file",
		Arguments: raw(map[string]string{"path": "/tmp/child.go", "content": "package child\n"})})
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: items, Ended: true, Status: "completed"}))
	x, y := taskRowCell(t, m)
	clickDrain(t, m, x, y)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	w := m.inspector.worker
	mainExpanded, mainThinking, pageThinking := tb.expanded, tb.thinking, w.thinking
	screen(m)
	left, _ := m.inspectorBounds()
	move(m, left+4, 5)
	press(t, m, key('o', tea.ModCtrl), key('h', tea.ModAlt))
	if !w.expanded || w.thinking == pageThinking || tb.expanded != mainExpanded || tb.thinking != mainThinking {
		t.Fatalf("toggles: page %v/%v main %v/%v", w.expanded, w.thinking, tb.expanded, tb.thinking)
	}
	// The expanded write card shows its button in the pane.
	screen(m)
	var target hitRect
	found := false
	for yy := 2; yy < m.height-2 && !found; yy++ {
		for xx := left; xx < m.width; xx++ {
			if _, rect, ok := m.paneInspectBlock(xx, yy); ok {
				target, found = rect, true
				break
			}
		}
	}
	if !found {
		t.Fatalf("no button in the recording\n%s", screen(m))
	}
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
func TestWorkerPageFullscreenNeverSends(t *testing.T) {
	m, d, tb, script := workerSession(t, 160, 40)
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: childItems(1), Busy: true}))
	x, y := taskRowCell(t, m)
	clickDrain(t, m, x, y)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	m.update(tea.WindowSizeMsg{Width: 50, Height: 24})
	require.That(t, m.inspectorFullscreen(), "not full screen")
	mustContain(t, m, "CHILD_PROMPT")
	typeText(t, m, "hi")
	press(t, m, key(tea.KeyEnter))
	noRequest(t, d)
	if tb.editor.Value() != "" {
		t.Fatalf("typed into the hidden editor: %q", tb.editor.Value())
	}
	checkGeometry(t, m, 50, 24)
	checkGeometry(t, m, 40, 12)
}

// Two clients in one process keep their own pages.
func TestWorkerPagePerModel(t *testing.T) {
	m1, d1, _, s1 := workerSession(t, 160, 40)
	m2, d2, _, s2 := workerSession(t, 160, 40)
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
