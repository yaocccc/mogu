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
	"github.com/yaocccc/mogu/internal/view"
)

func queueFixture(meta *proto.SessionMeta, texts ...string) {
	meta.PendingOperations = nil
	meta.QueuedPreviews = map[string]proto.QueuedPreview{}
	for i, text := range texts {
		id := "q" + itoa(i)
		meta.PendingOperations = append(meta.PendingOperations, proto.OperationStatus{OperationID: id, State: "queued", Seq: 1})
		meta.QueuedPreviews[id] = proto.QueuedPreview{Text: text}
	}
}

func TestQueueScrollsWithTranscript(t *testing.T) {
	t.Parallel()
	m, tb := inspectorFixture(t, 88, 28, view.Item{ID: "a", Role: "assistant", Text: strings.Repeat("history\n\n", 80)})
	tb.follow = true
	screen(m)
	body, doc, bottom := m.lay.bodyHeight, tb.doc.DocumentRows, tb.offset
	queueFixture(&tb.snapshot.Meta, "queued preview")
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
	queueFixture(&tb.snapshot.Meta)
	screen(m)
	require.That(t, tb.offset == reading && !tb.follow && tb.queueHeight == 0)
	queueFixture(&tb.snapshot.Meta, "queued preview", "another message")
	require.That(t, queueRow() == -1 && tb.offset == reading && !tb.follow)
	latest := m.lay.latest
	clickAt(t, m, m.lay.mainX+latest.x, latest.y)
	require.That(t, queueRow() >= 0 && tb.follow && tb.offset == bottom+tb.queueHeight)
}

func TestCancelPendingWhileReadingHistory(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.snapshot.Items[0].Text = strings.Repeat("history\n\n", 80)
	tb.dirty, tb.follow = true, true
	queueFixture(&tb.snapshot.Meta, "remote preview")
	tb.unsent = map[string]echo{"q0": {draft: "queued for editing [image1]", images: []view.Image{imgA}, source: tb.logicalID}}
	tb.editor.SetValue("new [image1]")
	tb.images = []view.Image{imgB}
	mustContain(t, m, "queued for editing")
	m.scroll(-20)
	mustNotContain(t, m, "queued for editing")
	reading := tb.offset
	cancelled := proto.OperationStatus{OperationID: "q0", LogicalID: tb.logicalID, State: "cancelled", Seq: 2}
	d.on(proto.MethodSessionCancelPending, fixedReply(cancelled, nil))
	press(t, m, key(tea.KeyUp, tea.ModAlt))
	var ref proto.OperationRef
	expect(t, d, proto.MethodSessionCancelPending, &ref)
	require.That(t, ref.OperationID == "q0", ref)
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { queueFixture(meta) })
	screen(m)
	drain(t, m, m.operationUpdate(tb, cancelled))
	require.That(t, tb.editor.Value() == "queued for editing [image1]\n\nnew [image2]" && slices.Equal(tb.images, []view.Image{imgA, imgB}), tb.editor.Value(), tb.images)
	require.That(t, !tb.follow && tb.offset == reading && tb.queueHeight == 0, tb.follow, tb.offset, reading, tb.queueHeight)
}

func TestQueueWithoutMessagesAndShortViewport(t *testing.T) {
	t.Parallel()
	m, tb := inspectorFixture(t, 70, 24)
	tb.follow = true
	queueFixture(&tb.snapshot.Meta, "before first message")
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
	queueFixture(&tb.snapshot.Meta)
	mustNotContain(t, m, "before first message")
	require.That(t, m.showDashboard(tb))
}

func TestRoutedQueuePreview(t *testing.T) {
	t.Parallel()
	m := &Model{height: 36}
	m.opts.Theme.Language = i18n.Chinese
	m.opts.Keys = config.DefaultBindings()
	x := newTab()
	x.logicalID = "L"
	x.session, x.snapshot.Meta.Session, x.ready = "h", "h", true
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
	t.Parallel()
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
	t.Parallel()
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
	noQueuedRequest(t, d)
}

func TestPendingCreationWithoutSession(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	x := m.cur
	x.creationID, x.creationState = "creation", "create_unknown"
	d.on(proto.MethodOperationsAcknowledge, func(proto.Frame) (any, *proto.Error) {
		return proto.OperationStatus{OperationID: "creation", State: "acknowledged"}, nil
	})
	choosePending(t, m, "acknowledge")
	require.That(t, m.top() != nil && m.top().kind == kindConfirm, "missing creation confirmation")
	noQueuedRequest(t, d)
	press(t, m, key('y'))
	var ref proto.OperationRef
	expect(t, d, proto.MethodOperationsAcknowledge, &ref)
	require.That(t, ref.OperationID == "creation" && x.creationID == "", "creation did not settle")
	noQueuedRequest(t, d)
}

func TestPendingReceiptExplicitAcknowledgement(t *testing.T) {
	t.Parallel()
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
	noQueuedRequest(t, d)
	choosePending(t, m, "acknowledge")
	x.snapshot.Meta.PendingOperations = nil // settled while the prompt was open
	press(t, m, key('y'))
	noQueuedRequest(t, d)
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{op}
	d.on(proto.MethodOperationsAcknowledge, func(proto.Frame) (any, *proto.Error) {
		return proto.OperationStatus{LogicalID: "L", OperationID: "op", State: "acknowledged", Seq: 2}, nil
	})
	choosePending(t, m, "acknowledge")
	press(t, m, key('y'))
	expect(t, d, proto.MethodOperationsAcknowledge, &ref)
	require.That(t, ref.OperationID == "op" && m.pendingAction(x) == "", "acknowledgement did not settle")
	noQueuedRequest(t, d)
}
