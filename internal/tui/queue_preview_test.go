package tui

import (
	"slices"
	"strings"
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

func TestNativeQueuePreviewReuse(t *testing.T) {
	m, d := wideFixture(t)
	tb := focusLive(t, m, d, "a")
	meta := &tb.snapshot.Meta
	meta.Steering = []string{"**first**"}
	meta.FollowUp = []string{strings.Repeat("- long `prompt`\n", 256)}
	m.height = 30
	width := 76
	check := func(key string, rows int) {
		t.Helper()
		want := render.Queued(slices.Concat(meta.Steering, meta.FollowUp), key, width, rows, m.opts.Theme)
		got := m.queueLines(tb, width)
		require.That(t, slices.Equal(got, want), "stale native queue preview")
		got[0] = "modified"
	}
	meta.Actions.Dequeue = false
	check("", 9)
	check("", 9)
	allocs := testing.AllocsPerRun(5, func() { m.queueLines(tb, width) })
	if allocs > 32 {
		t.Fatalf("unchanged queue allocated %.0f times per redraw; want <= 32", allocs)
	}
	meta.Steering[0] = "**updated**"
	check("", 9)
	meta.FollowUp[0] = "new\n\n" + meta.FollowUp[0]
	check("", 9)
	meta.Actions.Dequeue = true
	key := m.keyLabel("app.message.dequeue")
	check(key, 9)
	width = 48
	check(key, 9)
	m.height = 12
	check(key, 4)
	m.opts.Theme.Language = i18n.Chinese
	check(key, 4)
	meta.Steering, meta.FollowUp = nil, nil
	require.That(t, m.queueLines(tb, width) == nil && m.queuePreview == nil)
}

func TestQueueScrollsWithTranscript(t *testing.T) {
	m, tb := inspectorFixture(t, 88, 28, true, view.Item{ID: "a", Role: "assistant", Text: strings.Repeat("history\n\n", 80)})
	tb.follow = true
	screen(m)
	body, doc, bottom := m.lay.bodyHeight, tb.doc.DocumentRows, tb.offset
	tb.snapshot.Meta.FollowUp = []string{"queued preview"}
	queueRow := func() int {
		return slices.IndexFunc(rowsOf(m), func(s string) bool { return strings.Contains(s, "queued preview") })
	}
	y := queueRow()
	require.That(t, y >= m.lay.bodyTop && y < m.lay.bodyTop+body && m.lay.bodyHeight == body && m.lay.bodyTop+body == m.lay.editorTop-1)
	require.That(t, tb.doc.DocumentRows == doc && tb.offset == bottom+tb.queueHeight && tb.follow)
	x := m.lay.mainX + m.lay.mainW*3/4
	_, _, hit := m.transcriptCell(x, y, false)
	pressAt(m, x, y)
	require.That(t, !hit && !m.sel.dragging && !m.inspectorOpen())
	releaseAt(m, x, y)

	m.scroll(-1)
	require.That(t, queueRow() == y+1 && m.lay.bodyHeight == body)
	m.wheel(tea.Mouse{X: x, Y: y, Button: tea.MouseWheelUp})
	require.That(t, tb.offset == bottom+tb.queueHeight-4)
	m.scroll(-body)
	require.That(t, queueRow() == -1 && m.lay.latest.w > 0 && !tb.follow)
	reading := tb.offset
	tb.snapshot.Meta.FollowUp = nil
	screen(m)
	require.That(t, tb.offset == reading && !tb.follow && tb.queueHeight == 0)
	tb.snapshot.Meta.Steering = []string{"queued preview", "another message"}
	require.That(t, queueRow() == -1 && tb.offset == reading && !tb.follow)
	latest := m.lay.latest
	clickAt(t, m, m.lay.mainX+latest.x, latest.y)
	require.That(t, queueRow() >= 0 && tb.follow && tb.offset == bottom+tb.queueHeight)
}

func dequeueKey(m *Model) tea.KeyPressMsg {
	if m.opts.Keys.Match("app.message.dequeue", "alt+q") {
		return key('q', tea.ModAlt) // Windows/WSL
	}
	return key(tea.KeyUp, tea.ModAlt)
}

func TestDequeueWhileReadingHistory(t *testing.T) {
	m, d := wideFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.snapshot.Meta.Actions.Dequeue = true
	tb.snapshot.Items[0].Text = strings.Repeat("history\n\n", 80)
	tb.dirty, tb.follow = true, true
	tb.snapshot.Meta.FollowUp = []string{"queued for editing"}
	mustContain(t, m, "queued for editing")
	m.scroll(-20)
	mustNotContain(t, m, "queued for editing")
	reading := tb.offset
	d.on(proto.MethodSessionDequeue, func(proto.Frame) (any, *proto.Error) {
		return proto.DequeueResult{FollowUp: []string{"queued for editing"}}, nil
	})
	press(t, m, dequeueKey(m))
	expect(t, d, proto.MethodSessionDequeue, nil)
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.FollowUp = nil })
	screen(m)
	require.That(t, tb.editor.Value() == "queued for editing" && !tb.follow && tb.offset == reading && tb.queueHeight == 0)
}

func TestQueueWithoutMessagesAndShortViewport(t *testing.T) {
	m, tb := inspectorFixture(t, 70, 24, true)
	tb.follow = true
	tb.snapshot.Meta.Steering = []string{"before first message"}
	mustContain(t, m, "before first message")
	require.That(t, !m.showDashboard(tb))
	checkGeometry(t, m, 70, 8)
	// The viewport begins inside the bubble. Scrolling one row up must
	// reveal the preceding line, not repeat the whole preview.
	queue := m.queueLines(tb, m.lay.mainW)
	// The scrollbar overlays the last column after a manual scroll.
	content := func(row string) string {
		return strings.TrimSpace(ansi.Strip(ansi.Truncate(row, m.lay.mainW-1, "")))
	}
	for i := 0; i < 2; i++ {
		rows := rowsOf(m)
		start := len(queue) - m.lay.bodyHeight - i
		require.That(t, start >= 0 && content(rows[m.lay.bodyTop]) == content(queue[start]), rows[m.lay.bodyTop], start)
		m.scroll(-1)
	}
	checkGeometry(t, m, 70, 24)
	mustContain(t, m, "before first message")
	tb.snapshot.Meta.Steering = nil
	mustNotContain(t, m, "before first message")
	require.That(t, m.showDashboard(tb))
}

func TestRoutedQueuePreview(t *testing.T) {
	m := &Model{height: 36}
	m.opts.Theme.Language = i18n.Chinese
	m.opts.Keys = config.DefaultBindings()
	x := newTab()
	x.logicalID = "L"
	x.session = "h"
	x.snapshot.Meta.Source = "codex"
	x.footer.modelsFor = "h"
	x.footer.models.Routes = []proto.ModelRoute{{RouteID: "r", BackendID: "codex", Model: "m"}}
	id := m.submitStep(x, turnSettings{route: "r"}, "next", "第一条", "第一条", nil).r.op
	local := proto.OperationStatus{OperationID: id, LogicalID: "L", RouteID: "r", State: "queued", Thinking: "high", Seq: 2}
	remote := proto.OperationStatus{OperationID: "other", LogicalID: "L", RouteID: "r", State: "queued", Seq: 2}
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{local, remote}
	x.snapshot.Meta.QueuedPreviews = map[string]proto.QueuedPreview{"other": {Text: "\x1b[31m第二条\x1b[0m\n正文"}}
	show := func() string { return strings.Join(m.queueLines(x, 80), "\n") }
	got := show()
	for _, want := range []string{"你 · 排队中", "第一条", "第二条 正文", "codex · m high", "编辑首条"} {
		require.Thatf(t, strings.Contains(ansi.Strip(got), want), "missing %q in %s", want, got)
	}
	require.That(t, !strings.Contains(got, "\x1b[31m") && !strings.Contains(got, id), "unsafe control or ID in preview", got)
	local.State, local.Seq = "cancelled", 7
	m.operationUpdate(x, local)
	if got = show(); strings.Contains(got, "第一条") || !strings.Contains(got, "撤回首条") || x.editor.Value() != "第一条" {
		t.Fatal("cancellation did not return only the author's draft", got)
	}
	remote.State, remote.Seq = "accepted", 5
	m.operationUpdate(x, remote)
	if got = show(); got != "" {
		t.Fatalf("stale queue after acceptance: %s", got)
	}
}

func TestPendingActionReplacesCommands(t *testing.T) {
	m := &Model{conn: &client.Client{}}
	m.opts.Keys = config.DefaultBindings()
	x := newTab()
	m.cur = x
	x.session, x.ready, x.logicalID = "h", true, "l"
	for _, name := range []string{"operation", "resume-next", "recover-input", "ack-operation", "cancel-next"} {
		_, ok := findBuiltin(name)
		require.That(t, !ok, "obsolete command", name)
	}
	require.That(t, m.pendingAction(x) == "", "offered action while idle")
	x.snapshot.Meta.QueuePaused = true
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{{OperationID: "a", State: "queued", Seq: 2}}
	require.That(t, m.pendingAction(x) == pendingResume && m.runPendingAction(x) != nil, "missing resume action")
	x.snapshot.Meta.PendingOperations = append(x.snapshot.Meta.PendingOperations, proto.OperationStatus{OperationID: "b", State: "unknown", Seq: 4})
	require.That(t, m.pendingAction(x) == pendingInspect, "uncertain input must be checked first")
	m.runPendingAction(x)
	p := m.top()
	require.That(t, p != nil && len(p.options) == 2 && p.options[0].value == pendingInspect && p.options[1].value == "acknowledge", "expected explicit review, not resume")
	m.pop(p)
	x.latest = map[string]proto.OperationStatus{"b": {State: "acknowledged", Seq: 7}}
	require.That(t, m.pendingAction(x) == pendingResume, "stale uncertainty")
	x.snapshot.Meta.Busy = true
	require.That(t, m.pendingAction(x) == "", "busy queue should not resume")
}

func TestPendingRecoverOfflineByClick(t *testing.T) {
	m, d := modelFixture(t)
	x := m.cur
	m.dropConnection()
	m.holdInput(x, "a", echo{draft: "first"})
	m.holdInput(x, "b", echo{draft: "second [image1]", images: []view.Image{imgA}})
	_ = m.View()
	hit := m.lay.pending
	require.That(t, hit.w > 0, "missing offline action")
	drain(t, m, pressAt(m, m.lay.mainX+hit.x, hit.y))
	p := m.top()
	require.That(t, p != nil && len(p.options) == 2 && p.options[1].detail == "b", "missing held input")
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, x.editor.Value() == "second [image1]" && slices.Equal(x.images, []view.Image{imgA}) && len(x.uncertain) == 1 && x.uncertain["a"].draft == "first", "wrong draft or attachments")
	noRequest(t, d)
}

func TestPendingCreationWithoutSession(t *testing.T) {
	m, d := modelFixture(t)
	x := m.cur
	x.creationID, x.creationState = "creation", "create_unknown"
	d.on(proto.MethodOperationsAcknowledge, func(proto.Frame) (any, *proto.Error) {
		return proto.OperationStatus{OperationID: "creation", State: "acknowledged"}, nil
	})
	choosePending(t, m, "acknowledge")
	require.That(t, m.top() != nil && m.top().kind == kindConfirm, "missing creation confirmation")
	noRequest(t, d)
	press(t, m, key('y'))
	var ref proto.OperationRef
	expect(t, d, proto.MethodOperationsAcknowledge, &ref)
	require.That(t, ref.OperationID == "creation" && x.creationID == "", "creation did not settle")
	noRequest(t, d)
}

func TestPendingReceiptExplicitAcknowledgement(t *testing.T) {
	m, d, x := boundFixture(t)
	op := proto.OperationStatus{LogicalID: "L", OperationID: "op", State: "unknown", Seq: 1}
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{op}
	d.on(proto.MethodOperationsGet, func(proto.Frame) (any, *proto.Error) { return op, nil })
	choosePending(t, m, pendingInspect)
	var ref proto.OperationRef
	expect(t, d, proto.MethodOperationsGet, &ref)
	require.That(t, ref.OperationID == "op" && m.top() == nil, "not a pure query")
	choosePending(t, m, "acknowledge")
	require.That(t, m.top() != nil && m.top().kind == kindConfirm, "missing confirmation")
	press(t, m, key(tea.KeyEnter)) // Cancel by default.
	noRequest(t, d)
	choosePending(t, m, "acknowledge")
	x.snapshot.Meta.PendingOperations = nil // settled while the prompt was open
	press(t, m, key('y'))
	noRequest(t, d)
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{op}
	d.on(proto.MethodOperationsAcknowledge, func(proto.Frame) (any, *proto.Error) {
		return proto.OperationStatus{LogicalID: "L", OperationID: "op", State: "acknowledged", Seq: 2}, nil
	})
	choosePending(t, m, "acknowledge")
	press(t, m, key('y'))
	expect(t, d, proto.MethodOperationsAcknowledge, &ref)
	require.That(t, ref.OperationID == "op" && m.pendingAction(x) == "", "acknowledgement did not settle")
	noRequest(t, d)
}
