package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func TestRoutedQueuePreview(t *testing.T) {
	m := &Model{routes: true, height: 36}
	m.opts.Theme.Language = i18n.Chinese
	m.opts.Keys = config.DefaultBindings()
	x := newTab()
	x.logicalID = "L"
	x.session = "h"
	x.footer.modelsFor = "h"
	x.footer.models.Routes = []proto.ModelRoute{{RouteID: "r", BackendID: "codex", Model: "m"}}
	id := m.submitStep(x, "r", 1, "next", "第一条", "第一条", nil).r.op
	local := proto.OperationStatus{OperationID: id, LogicalID: "L", RouteID: "r", State: "queued", Thinking: "high", Seq: 2}
	remote := proto.OperationStatus{OperationID: "other", LogicalID: "L", RouteID: "r", State: "queued", Seq: 2}
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{local, remote}
	x.snapshot.Meta.QueuedPreviews = map[string]proto.QueuedPreview{"other": {Text: "\x1b[31m第二条\x1b[0m\n正文"}}
	show := func() string { return strings.Join(m.extraLines(x, 80), "\n") }
	got := show()
	for _, want := range []string{"你 · 排队中", "第一条", "第二条 正文", "codex · m high", "编辑首条"} {
		if !strings.Contains(ansi.Strip(got), want) {
			t.Fatalf("missing %q in %s", want, got)
		}
	}
	if strings.Contains(got, "\x1b[31m") || strings.Contains(got, id) {
		t.Fatal("unsafe control or ID in preview", got)
	}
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
	m := &Model{routes: true, conn: &client.Client{}}
	m.opts.Keys = config.DefaultBindings()
	x := newTab()
	m.cur = x
	x.session, x.ready, x.logicalID = "h", true, "l"
	for _, name := range []string{"operation", "resume-next"} {
		if _, ok := findBuiltin(name); ok {
			t.Fatal("obsolete command", name)
		}
	}
	if m.pendingAction(x) != "" {
		t.Fatal("offered action while idle")
	}
	x.snapshot.Meta.QueuePaused = true
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{{OperationID: "a", State: "queued", Seq: 2}}
	if m.pendingAction(x) != pendingResume || m.runPendingAction(x) == nil {
		t.Fatal("missing resume action")
	}
	x.snapshot.Meta.PendingOperations = append(x.snapshot.Meta.PendingOperations, proto.OperationStatus{OperationID: "b", State: "unknown", Seq: 4})
	if m.pendingAction(x) != pendingInspect || m.runPendingAction(x) == nil {
		t.Fatal("uncertain input must be checked first")
	}
	x.latest = map[string]proto.OperationStatus{"b": {State: "acknowledged", Seq: 7}}
	if m.pendingAction(x) != pendingResume {
		t.Fatal("stale uncertainty")
	}
	x.snapshot.Meta.Busy = true
	if m.pendingAction(x) != "" {
		t.Fatal("busy queue should not resume")
	}
}
