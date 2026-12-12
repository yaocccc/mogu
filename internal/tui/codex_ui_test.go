package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestCodexNativeSpeedAndFirstEcho(t *testing.T) {
	x := newTab()
	x.id, x.session, x.logicalID, x.ready = 1, "h", "l", true
	x.snapshot.Meta.SelectedRoute = "r"
	m := &Model{routes: true, cur: x, tabs: []*tab{x}, previews: map[string]*proto.ModelsPreviewResult{"": {Routes: []proto.ModelRoute{{RouteID: "r", Provider: "codex", Available: true, Speeds: []string{"normal", "fast", "ultrafast"}}}}}}
	if row := m.settingRow(x, true); len(row.values) != 4 || row.labels[3] != "ultrafast" {
		t.Fatal(row)
	}
	if _, ok := m.slash("/ultrafast"); !ok || x.speed != "ultrafast" {
		t.Fatal(x.speed)
	}
	x.echo = &echo{text: "hello", draft: "hello"}
	x.sending = true
	step := m.submitStep(x, "r", 1, "next", "hello", "hello", nil)
	if p := step.p.(proto.SubmitParams); p.Speed != "ultrafast" {
		t.Fatal(p)
	}
	_, err := m.response(client.Message{Tag: step.r, Frame: proto.Frame{Result: raw(proto.OperationStatus{OperationID: step.r.op, LogicalID: "l", State: "accepted", Seq: 5})}})
	if err != nil || m.showDashboard(x) || len(x.items()) != 1 || x.items()[0].Text != "hello" {
		t.Fatal(err, x.items())
	}
	x.snapshot.Items = []view.Item{{ID: "native", Role: "user", Text: "hello"}}
	x.settleEcho()
	require.That(t, x.echo == nil && len(x.items()) == 1, "duplicated user item")
	if p := m.submitStep(x, "r", 1, "steer", "other", "other", nil).p.(proto.SubmitParams); p.Speed != "" {
		t.Fatal("speed on steer")
	}
}

func TestWorkingTurnLabel(t *testing.T) {
	start := time.Now()
	for i, want := range []string{"1 turn ·", "2 turns ·"} {
		if got := workingText(view.Working{Started: start, Turn: i + 1}, start.Add(time.Second), true); !strings.HasPrefix(got, want) {
			t.Fatal(got)
		}
	}
}

func TestCodexAsyncUIAndStartupTitle(t *testing.T) {
	x := newTab()
	x.session, x.logicalID, x.ready = "h", "opaque", true
	m := &Model{cur: x, tabs: []*tab{x}, answered: map[string]bool{}, routes: true}
	m.recent = []proto.SessionSummary{{LogicalID: x.logicalID, NativeID: "native"}}
	require.That(t, m.tabName(x) != "opaque", "exposed logical id")
	m.running = []proto.SessionInfo{{LogicalID: "opaque", Session: "h", Title: "real title"}}
	if m.tabName(x) != "real title" {
		t.Fatal(m.tabName(x))
	}
	x.snapshot.Meta.Dialogs = []proto.Dialog{{Method: "input", ID: "q", Title: askQuestionTitle, BindingEpoch: 1, Placeholder: `{"questions":[{"question":"Where?","options":["A","B"]}]}`}}
	m.syncDialogs()
	require.That(t, x.canAnswer() && x.ask.quest != nil && x.ask.quest.Questions[0].Options[1] == "B", "question not interactive")
}

func TestCodexHandoffReason(t *testing.T) {
	x := newTab()
	x.logicalID = "logical"
	m := &Model{cur: x, tabs: []*tab{x}, routes: true}
	step := m.submitStep(x, "pi", 2, "next", "continue", "continue", nil)
	m.operationUpdate(x, proto.OperationStatus{
		OperationID: step.r.op, LogicalID: x.logicalID, State: "failed",
		Reason: "handoff_credential_material", Seq: 7,
	})
	if x.editor.Value() != "continue" || !strings.Contains(m.toast.text, "sensitive data") || !strings.Contains(m.toast.text, "Switch back") || strings.Contains(m.toast.text, "handoff_") {
		t.Fatal("handoff failure did not explain the restored draft", m.toast.text)
	}
}

func TestCrossProjectTabTitles(t *testing.T) {
	m := &Model{logical: true, conn: &client.Client{}, historyVersion: 2}
	m.opts.Cwd = "/mogu"
	a, b := m.addTab("/agent"), m.addTab("/agent")
	a.logicalID, b.logicalID = "one", "two"
	m.cur = a
	m.recent = []proto.SessionSummary{{LogicalID: "local", Name: "Current project"}}
	require.That(t, m.requestTabTitles() != nil, "missing title request")
	r := request{version: 2, titleTabs: map[string]int{"one": a.id, "two": b.id}}
	m.acceptTabTitles(r, []proto.SessionSummary{{LogicalID: "two", FirstMessage: "Second task"}, {LogicalID: "one", Name: "First task"}})
	if m.tabName(a) != "First task" || m.tabName(b) != "Second task" || len(m.recent) != 1 {
		t.Fatal("mixed title rows", m.tabName(a), m.tabName(b), m.recent)
	}
	m.historyVersion++
	m.acceptTabTitles(r, []proto.SessionSummary{{LogicalID: "one", Name: "Stale"}})
	require.That(t, m.tabName(a) == "First task", "accepted stale name")
}

func TestImportedModelExactRoute(t *testing.T) {
	x := newTab()
	x.session, x.logicalID, x.ready = "h", "l", true
	x.snapshot.Meta.Source = "original"
	x.snapshot.Meta.Model = view.ModelInfo{ID: "same", Provider: "codex"}
	x.snapshot.Meta.Thinking = "high"
	match := proto.ModelRoute{BackendID: "original", RouteID: "original-id", Provider: "codex", Model: "same", Available: true, Thinking: []string{"high"}}
	other := match
	other.BackendID, other.RouteID = "other", "wrong-id"
	pv := &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{other, match}, DefaultRoute: other.RouteID, Current: view.ModelInfo{ID: "unrelated"}}
	m := &Model{routes: true, cur: x, previews: map[string]*proto.ModelsPreviewResult{"": pv}}
	if r, level := m.selectedRoute(x); r.RouteID != "original-id" || level != "high" {
		t.Fatal(r, level)
	}
	pv.Routes = pv.Routes[:1]
	if r, _ := m.selectedRoute(x); r.RouteID != "" {
		t.Fatal("guessed same model on different instance")
	}
	if model, level := m.shownSettings(x); model.ID != "same" || level != "high" {
		t.Fatal(model, level)
	}
}

func TestHandoffFailureHints(t *testing.T) {
	m := &Model{}
	for reason, hint := range map[string]string{
		"unsupported_images":         "accepts images",
		"handoff_unextractable_text": "usable text",
		"source_tail_unverified":     "source history",
		"target_unverified":          "target session",
		"handoff_unverified":         "verify the handoff",
	} {
		if !failedBeforeWrite(reason) || !strings.Contains(m.unsentReason(reason), hint) {
			t.Fatal(reason, m.unsentReason(reason))
		}
	}
}
