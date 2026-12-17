package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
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

func clickTaskRow(t *testing.T, m *Model) {
	t.Helper()
	x, y := taskRowCell(t, m)
	clickDrain(t, m, x, y)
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
	clickTaskRow(t, m)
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
	clickTaskRow(t, m)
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
	replyX, _ := cellOf(t, m, "CHILD_REPLY_0")
	require.That(t, replyX == m.lay.detailX+2, "reply should start one cell after the divider")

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
	require.Thatf(t, m.inspector.offset == before, "followed while scrolled up: %d -> %d", before, m.inspector.offset)
	// Unchanged keeps the items.
	pollPage(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, &p)
	require.Thatf(t, p.Revision == 3 && len(m.inspector.worker.items) == 32, "unchanged: %+v %d", p, len(m.inspector.worker.items))
	// Esc goes back to the main session as it was.
	press(t, m, key(tea.KeyEscape))
	require.Thatf(t, !m.inspectorOpen() && tb.editor.Value() == "main draft" && tb.offset == mainOffset, "back: open=%v draft=%q offset=%d", m.inspectorOpen(), tb.editor.Value(), tb.offset)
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
			clickTaskRow(t, m)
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
	clickTaskRow(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	wheelAt(m, m.lay.detailX+4, 10, false)
	wheelAt(m, m.lay.detailX+4, 10, false)
	mustContain(t, m, "已省略较早的 12 项内容", "记录不完整 · failed", "WORKER_CHILD_CRASHED")
	m.setLanguage(i18n.English)
	mustContain(t, m, "12 earlier items omitted", "Incomplete recording · failed", "WORKER_CHILD_CRASHED")

	// A failed read after content keeps what was shown.
	m2, d2, _, script2 := workerSession(t, 160, 40)
	script2.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: childItems(1), Busy: true})).then(unavailable(proto.WorkerTranscriptFailed))
	clickTaskRow(t, m2)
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
	clickTaskRow(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	w := m.inspector.worker
	mainExpanded, mainThinking, pageThinking := tb.expanded, tb.thinking, w.thinking
	screen(m)
	left, _ := m.inspectorBounds()
	move(m, left+4, 5)
	press(t, m, key('o', tea.ModCtrl), key('h', tea.ModAlt))
	require.Thatf(t, w.expanded && w.thinking != pageThinking && tb.expanded == mainExpanded && tb.thinking == mainThinking, "toggles: page %v/%v main %v/%v", w.expanded, w.thinking, tb.expanded, tb.thinking)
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

// Ported from pi-goui hostui worker_input_test.go and worker_report_test.go,
// with Mogu's bilingual labels.

func inputList(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "- path-%02d.go\n", i)
	}
	return b.String()
}

func contractPrompt(files int) string {
	var paths []string
	for i := range files {
		paths = append(paths, fmt.Sprintf("file-%d.go", i))
	}
	raw, _ := json.Marshal(map[string]any{"objective": "修复 **问题**", "mode": "implement", "allowedPaths": paths, "preExistingUserChanges": paths, "acceptanceCriteria": []string{"tests pass"}})
	return workerContractPrefix + string(raw) + "\n最终仅返回 JSON；格式：\n{\"status\":\"completed\"}"
}

func TestWorkerInputContractFormatting(t *testing.T) {
	original := contractPrompt(12)
	for _, c := range []struct {
		lang i18n.Language
		want []string
		fold string
	}{
		{i18n.Chinese, []string{"**目标：** 修复 **问题**", "### 允许修改", "### 已有改动", "### 验收条件", "**模式：** implement"}, "展开剩余 7 项"},
		{i18n.English, []string{"**Objective:** 修复 **问题**", "### Allowed paths", "### Existing changes", "### Acceptance criteria", "**Mode:** implement"}, "Show 7 more"},
	} {
		got, preview := workerInputMarkdown(original, true, c.lang)
		require.That(t, preview == "修复 **问题**", "missing contract preview")
		// The prefix line and values are data: never translated.
		want := append(c.want, strings.TrimSpace(workerContractPrefix), "` file-11.go `", "tests pass", "最终仅返回 JSON；格式：", "\"status\": \"completed\"")
		for _, w := range want {
			require.Thatf(t, strings.Contains(got, w), "%s: missing %q in %s", c.lang, w, got)
		}
		formatted, actions, _ := workerInputItems([]view.Item{{ID: "contract", Role: "user", Text: original}}, true, nil, c.lang)
		require.Thatf(t, len(actions) == 2 && !strings.Contains(formatted[0].Text, "file-11.go") && strings.Contains(formatted[0].Text, c.fold), "%s: contract file arrays not folded: %s", c.lang, formatted[0].Text)
	}
	for _, original := range []string{"normal **markdown**", `{"path":"a.go"}`, `{"objective":"work","allowedPaths":[`, `{"objective":"work"} garbage`} {
		got, preview := workerInputMarkdown(original, true, i18n.English)
		require.That(t, got == original && preview == "", "rewrote non-contract", original)
	}
	got, _ := workerInputMarkdown(`{"objective":"work","unknown":{"n":90071992547409931234},"allowedPaths":[1,null,{"a":true}]}`, true, i18n.English)
	for _, want := range []string{"90071992547409931234", "null", "true", "### unknown"} {
		require.That(t, strings.Contains(got, want), "lost unknown value", want, got)
	}
}

func TestWorkerInputListsPreserveBlocks(t *testing.T) {
	marker := func() string { return "\ue000" }
	zh := i18n.Chinese
	for _, source := range []string{inputList(8), inputList(12) + "lazy continuation of last item", "```md\n" + inputList(12) + "```", "~~~\n" + inputList(12) + "~~~", "    - code\n    - code"} {
		got, actions := workerInputLists(source, "u", nil, marker, zh)
		require.That(t, got == source && len(actions) == 0, "changed short list/code", got)
	}
	source := inputList(12)
	folded, actions := workerInputLists(source, "u", nil, marker, zh)
	require.That(t, len(actions) == 1 && strings.Contains(folded, "path-04.go") && !strings.Contains(folded, "path-05.go") && strings.Contains(folded, "展开剩余 7 项"), "bad folded list", folded)
	expanded, _ := workerInputLists(source, "u", map[string]bool{actions[0].Key: true}, marker, zh)
	require.That(t, strings.Contains(expanded, "path-11.go") && strings.Contains(expanded, "收起列表"), "missing expanded content")
	// The key is stable across growth and languages.
	grown, grownActions := workerInputLists(source+"- added.go\n", "u", map[string]bool{actions[0].Key: true}, marker, i18n.English)
	require.That(t, grownActions[0].Key == actions[0].Key && strings.Contains(grown, "added.go") && strings.Contains(grown, "Collapse list"), "streamed list lost expansion")
	_, other := workerInputLists(source, "other-message", nil, marker, zh)
	require.That(t, other[0].Key != actions[0].Key, "messages share list state")
	nested := ""
	for i := range 10 {
		nested += fmt.Sprintf("%d. outer-%d\n   - inner-%d\n\n   continuation-%d\n", i+1, i, i, i)
	}
	got, _ := workerInputLists(nested, "u", nil, marker, zh)
	require.That(t, strings.Contains(got, "inner-4") && strings.Contains(got, "continuation-4") && !strings.Contains(got, "inner-5"), "split nested item", got)
}

const reportFixture = `{"status":"completed","summary":["恢复中间活动","保留 **Markdown**"],"changed_files":["a` + "`" + `.go"],"validation":[{"command":"go test ./...","result":"passed","details":"全部通过","custom":9007199254740993}],"acceptance":[{"criterion":"完整显示","result":"failed","evidence":"尚有问题"}],"findings":[{"severity":"P2","problem":"问题细节"}],"risks":["未进行真实终端验收"],"out_of_scope":["部署"],"recommended_next_action":["检查结果"],"unknown":{"number":900719925474099312345,"nested":[true,null]}}`

func TestWorkerReportMarkdown(t *testing.T) {
	values := []string{"completed", "- 恢复中间活动", "go test ./...", "passed", "failed", "尚有问题", "未进行真实终端验收", "问题细节", "9007199254740993", "900719925474099312345", "\"nested\""}
	for lang, labels := range map[i18n.Language][]string{
		i18n.Chinese: {"**状态：** completed", "## 摘要", "## 验证", "## 验收", "## 风险", "## 改动文件", "## 发现", "## 范围外事项", "## 后续建议", "## 其他字段", "- **条件：** 完整显示"},
		i18n.English: {"**Status:** completed", "## Summary", "## Verification", "## Acceptance", "## Risks", "## Changed files", "## Findings", "## Out of scope", "## Next steps", "## Other fields", "- **Criterion:** 完整显示"},
	} {
		got := workerReportMarkdown(reportFixture, lang)
		for _, want := range append(labels, values...) {
			require.Thatf(t, strings.Contains(got, want), "%s: missing %q in %s", lang, want, got)
		}
		require.That(t, workerReportMarkdown("```json\n"+reportFixture+"\n```", lang) == got, "fenced report differs")
	}
	for _, source := range []string{`{"status":"completed"}`, `{"x":1}`, `[1,2]`, `{"status":"completed","summary":[`, reportFixture + " trailing", "# Normal Markdown", "```json\n{\"path\":\"a.go\"}\n```"} {
		require.Thatf(t, workerReportMarkdown(source, i18n.Chinese) == source, "rewrote non-report %q", source)
	}
	odd := workerReportMarkdown(`{"status":"custom","summary":[{"unexpected":42},null,7],"validation":[],"acceptance":[{}]}`, i18n.Chinese)
	for _, want := range []string{"custom", "unexpected", "42", "null", "7", "{}"} {
		require.Thatf(t, strings.Contains(odd, want), "lost atypical field %s", want)
	}
	require.That(t, !strings.Contains(odd, "## 验证"), "empty list section retained")
}

func TestWorkerReportOnlyLastAssistantAndImmutable(t *testing.T) {
	items := []view.Item{{ID: "old", Role: "assistant", Text: reportFixture}, {ID: "tool", Role: "tool", Text: reportFixture}, {ID: "final", Role: "assistant", Text: reportFixture}}
	formatted := workerReportItems(items, i18n.Chinese)
	require.That(t, formatted[0].Text == reportFixture && formatted[1].Text == reportFixture && formatted[2].Text != reportFixture, "incorrect target")
	require.That(t, items[2].Text == reportFixture, "mutated source")
	items[2].Text = "Ordinary final reply"
	require.That(t, workerReportItems(items, i18n.Chinese)[0].Text == reportFixture, "converted an earlier report")
}

func TestWorkerReportCompactSpacing(t *testing.T) {
	source := `{"status":"completed","summary":["first","second"],"validation":[{"command":"go test ./...","result":"passed"},{"command":"git diff --check","result":"passed"}],"acceptance":[{"criterion":"works","result":"passed","evidence":"verified"}]}`
	got := workerReportMarkdown(source, i18n.Chinese)
	require.That(t, strings.Contains(got, "- first\n- second\n"), "summary became a loose list")
	for _, unwanted := range []string{"\n\n\n", "---", "**结果：**\n", "**证据：**\n", "```"} {
		require.Thatf(t, !strings.Contains(got, unwanted), "unnecessary spacing/block %q in %s", unwanted, got)
	}
	for _, wanted := range []string{"- **结果：** passed\n- **命令：**", "- **条件：** works\n- **结果：** passed\n- **证据：** verified"} {
		require.Thatf(t, strings.Contains(got, wanted), "fields not compact: %s", got)
	}
	multiline := workerReportMarkdown(`{"status":"completed","summary":[],"validation":[{"command":"first\n\nlast"}]}`, i18n.English)
	require.That(t, strings.Contains(multiline, "```\nfirst\n\nlast\n```") && strings.Contains(multiline, "**Command:**"), "lost command content", multiline)
}

func TestWorkerReportCodeFenceSafety(t *testing.T) {
	var out strings.Builder
	workerReportFence(&out, "", "echo ``` then ```` end")
	require.That(t, strings.HasPrefix(out.String(), "`````\n"), "unsafe command fence")
}

func TestWorkerContractNarrowPane(t *testing.T) {
	m, _, _, script := workerSession(t, 160, 40)
	items := childItems(30)
	items[0].Text = `{"title":"检查标题","objective":"SELECT_ME","mode":"scout"}`
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: items, Busy: true, Model: strings.Repeat("模型", 40)}))
	clickTaskRow(t, m)
	checkGeometry(t, m, 40, 12)
	mustContain(t, m, "› 任务契约  检查标题")
	mustNotContain(t, m, "SELECT_ME")
	// A live theme switch must update the contract and the selected session together.
	previous := m.inspectorView()[1]
	theme, err := config.LoadTheme("gradient-azure")
	require.NoError(t, err)
	m.setTheme(theme, "gradient-azure")
	active, _, _ := strings.Cut(render.ActiveSessionRow("", 2, m.opts.Theme), "m")
	background := active + "m"
	rows := m.inspectorView()
	require.That(t, !strings.Contains(previous, background), "contract kept the previous theme background")
	require.That(t, strings.HasPrefix(rows[1], " "+background) && !strings.Contains(rows[2], background), "collapsed contract background")
	wheelAt(m, 5, 6, false)
	before := m.inspector.offset
	require.That(t, before > 0 && !m.inspector.worker.follow, "expected a paused recording")
	cx, cy := cellOf(t, m, "任务契约")
	require.That(t, cy == 1, "contract moved on scroll")
	clickCell(m, cx, cy)
	checkGeometry(t, m, 40, 12)
	x, y := cellOf(t, m, "SELECT_ME")
	rows = m.inspectorView()
	require.That(t, strings.HasPrefix(ansi.Strip(rows[y]), " 目标："), "contract should have one cell of left padding")
	for i := cy; i <= y; i++ {
		require.Thatf(t, strings.HasPrefix(rows[i], " "+background) && strings.HasSuffix(rows[i], "\x1b[49m "), "contract background on row %d: %q", i, rows[i])
	}
	pressAt(m, x, y)
	dragAt(m, x+8, y)
	got, _ := clipboard(t, releaseAt(m, x+8, y))
	require.Thatf(t, got == "SELECT_ME", "copied %q", got)
	clickCell(m, cx, cy)
	mustNotContain(t, m, "SELECT_ME")
	require.That(t, m.inspector.offset == before && !m.inspector.worker.follow, "lost paused position")
}

// The page shows the contract and report as Markdown, folds long lists
// with a clickable toggle, and follows the UI language.
func TestWorkerPageFormatsContractAndReport(t *testing.T) {
	m, d, _, script := workerSession(t, 160, 60)
	items := []view.Item{
		{ID: "u1", Role: "user", Text: contractPrompt(12), MessageIndex: 1},
		{ID: "a1", Role: "assistant", Text: reportFixture, MessageIndex: 2},
	}
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: items, Ended: true, Status: "completed"}))
	clickTaskRow(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	w := m.inspector.worker
	require.That(t, w.items[0].Text == items[0].Text && w.items[1].Text == reportFixture, "recorded items changed")
	// The report is at the end, shown first while following.
	mustContain(t, m, "风险", "未进行真实终端验收", "其他字段")
	mustNotContain(t, m, "## 风险", "## 其他字段", `"risks":`)
	// The contract stays separate from the report even while following.
	mustContain(t, m, "› 任务契约", "修复 **问题**")
	mustNotContain(t, m, "允许修改", "file-4.go")
	cx, cy := cellOf(t, m, "任务契约")
	require.That(t, cy == 1 && m.pointerShapeAt(cx, cy) == pointerHand, "contract control")
	clickCell(m, cx, cy)
	mustContain(t, m, "目标： 修复 问题", "允许修改", "file-4.go", "展开剩余 7 项")
	goalX, _ := cellOf(t, m, "目标： 修复 问题")
	require.That(t, goalX == m.lay.detailX+2, "contract should start one cell after the divider")
	mustNotContain(t, m, "file-5.go")
	require.That(t, !strings.ContainsRune(screen(m), '\ue000'), "marker left on screen")
	tx, ty := cellOf(t, m, "展开剩余 7 项")
	if m.pointerShapeAt(tx, ty) != pointerHand {
		t.Fatalf("toggle is not a pointer target\n%s", screen(m))
	}
	require.That(t, m.pointerShapeAt(tx-3, ty) != pointerHand, "blank before the toggle is a target")
	clickCell(m, tx, ty)
	mustContain(t, m, "file-5.go", "file-11.go", "收起列表")
	require.That(t, w.inputExpanded[w.inputActions[0].Key], "not expanded")
	// The language switch keeps the expansion and relabels.
	m.setLanguage(i18n.English)
	mustContain(t, m, "Objective: 修复 问题", "Allowed paths", "file-11.go", "Collapse list", "Show 7 more")
	tx, ty = cellOf(t, m, "Collapse list")
	clickCell(m, tx, ty)
	mustNotContain(t, m, "Collapse list")
	clickCell(m, cx, cy)
	mustContain(t, m, "› Task contract", "未进行真实终端验收")
	mustNotContain(t, m, "Allowed paths")
	require.That(t, w.follow && !w.contractOpen, "closing contract did not restore following")
	noRequest(t, d)
	// The main session is untouched.
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "MAIN_PROMPT")
	mustNotContain(t, m, "Allowed paths")
}

// Plain prompts and replies are shown as sent.
func TestWorkerPageKeepsPlainMessages(t *testing.T) {
	m, d, _, script := workerSession(t, 160, 40)
	items := []view.Item{{ID: "u1", Role: "user", Text: `{"path":"a.go"}`, MessageIndex: 1}, {ID: "a1", Role: "assistant", Text: `{"status":"done"}`, MessageIndex: 2}}
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: items, Ended: true}))
	clickTaskRow(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	mustContain(t, m, `{"path":"a.go"}`, `{"status":"done"}`)
	require.That(t, len(m.inspector.worker.inputActions) == 0, "unexpected toggles")
}
