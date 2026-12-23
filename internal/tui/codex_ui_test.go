package tui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestCodexNativeSpeedAndFirstEcho(t *testing.T) {
	t.Setenv(proto.EnvStateDir, t.TempDir())
	x := newTab()
	x.id, x.session, x.logicalID, x.ready = 1, "h", "l", true
	x.snapshot.Meta.SelectedRoute = "r"
	m := &Model{daemonScope: daemonScope{cur: x, tabs: []*tab{x}}, previews: map[string]*proto.ModelsPreviewResult{"": {Routes: []proto.ModelRoute{{RouteID: "r", Provider: "codex", Available: true, Speeds: []string{"normal", "fast", "ultrafast"}}}}}}
	row := m.settingRow(x, true)
	require.That(t, len(row.values) == 4 && row.labels[3] == "ultrafast", row)
	m.setNativeSpeed(x, "ultrafast")
	require.That(t, m.preferredSpeed(m.previews[""].Routes[0]) == "ultrafast", m.routeSpeed)
	x.echo = &echo{text: "hello", draft: "hello"}
	x.sending = true
	step := m.submitStep(x, "r", 1, "next", "hello", "hello", nil)
	require.That(t, step.p.(proto.SubmitParams).Speed == "ultrafast", step.p)
	_, err := m.response(client.Message{Tag: step.r, Frame: proto.Frame{Result: raw(proto.OperationStatus{OperationID: step.r.op, LogicalID: "l", State: "accepted", Seq: 5})}})
	require.That(t, err == nil && !m.showDashboard(x) && len(x.items()) == 1 && x.items()[0].Text == "hello", err, x.items())
	x.snapshot.Items = []view.Item{{ID: "native", Role: "user", Text: "hello"}}
	x.settleEcho()
	require.That(t, x.echo == nil && len(x.items()) == 1, "duplicated user item")
	require.That(t, m.submitStep(x, "r", 1, "steer", "other", "other", nil).p.(proto.SubmitParams).Speed == "", "speed on steer")
}

func TestCodexNativeSpeedPersists(t *testing.T) {
	state := t.TempDir()
	t.Setenv(proto.EnvStateDir, state)
	fast := proto.ModelRoute{RouteID: "r", BackendID: "cx", Provider: "codex", Model: "m", Available: true, Speeds: []string{"normal", "fast"}}
	other := proto.ModelRoute{RouteID: "o", BackendID: "cx2", Provider: "codex", Model: "m", Available: true, Speeds: []string{"normal", "fast"}}
	plain := proto.ModelRoute{RouteID: "p", BackendID: "cx", Provider: "codex", Model: "m2", Available: true}
	preview := map[string]*proto.ModelsPreviewResult{"/w": {DefaultRoute: "r", Routes: []proto.ModelRoute{fast, other, plain}}}
	session := func() (*Model, *tab) {
		x := newTab()
		x.id, x.cwd, x.session, x.logicalID, x.ready = 1, "/w", "h", "l", true
		x.snapshot.Meta.SelectedRoute = "r"
		return &Model{daemonScope: daemonScope{cur: x, tabs: []*tab{x}}, previews: preview}, x
	}
	m, x := session()
	if row, ok := m.fastRow(x); !ok || row.value != "auto" {
		t.Fatal(row)
	}
	m.setNativeSpeed(x, "fast")

	// A restarted client reads tui.json: existing sessions and new drafts.
	m, x = session()
	row, _ := m.fastRow(x)
	require.That(t, row.value == "fast" && m.submitStep(x, "r", 1, "next", "a", "a", nil).p.(proto.SubmitParams).Speed == "fast", row)
	require.That(t, m.submitStep(x, "r", 1, "followUp", "a", "a", nil).p.(proto.SubmitParams).Speed == "", "speed on followUp")
	draft := newTab()
	draft.id, draft.cwd = 2, "/w"
	row, _ = m.fastRow(draft)
	require.That(t, row.value == "fast", row)
	// First send of a new session: no session catalog yet, only the preview.
	draft.session, draft.logicalID, draft.ready = "h2", "l2", true
	require.That(t, m.submitStep(draft, "r", 0, "next", "a", "a", nil).p.(proto.SubmitParams).Speed == "fast", "first turn")
	// Once loaded, the live catalog takes precedence over an older preview.
	draft.footer.modelsFor, draft.footer.models.Routes = draft.session, []proto.ModelRoute{other}
	require.That(t, m.submitSpeed(draft, "r", "next") == "", "route missing from live catalog")
	// A route becoming shared must not inherit a saved per-turn override.
	shared := fast
	shared.SharedSpeed = true
	draft.snapshot.Meta.SelectedRoute = shared.RouteID
	draft.footer.models.Routes = []proto.ModelRoute{shared}
	require.That(t, m.submitStep(draft, "r", 1, "next", "a", "a", nil).p.(proto.SubmitParams).Speed == "", "native preference on shared route")
	m.setNativeSpeed(draft, "auto")
	require.That(t, m.preferredSpeed(fast) == "fast", "shared route erased native preference")
	// Other instance and a model without tiers are unaffected.
	require.That(t, m.submitStep(x, "o", 1, "next", "a", "a", nil).p.(proto.SubmitParams).Speed == "", "other instance")
	require.That(t, m.submitStep(x, "p", 1, "next", "a", "a", nil).p.(proto.SubmitParams).Speed == "", "no speed tier")
	// A saved level the model no longer offers is ignored.
	m.speedPrefs()[m.thinkingKey(fast)] = "ultrafast"
	require.That(t, m.submitStep(x, "r", 1, "next", "a", "a", nil).p.(proto.SubmitParams).Speed == "", "unsupported level")

	// Choosing auto clears the saved choice on disk.
	m, x = session()
	m.setNativeSpeed(x, "normal")
	m, x = session()
	require.That(t, m.submitStep(x, "r", 1, "next", "a", "a", nil).p.(proto.SubmitParams).Speed == "normal", "explicit normal")
	m.setNativeSpeed(x, "auto")
	m, x = session()
	row, _ = m.fastRow(x)
	require.That(t, row.value == "auto" && len(m.speedPrefs()) == 0 && m.submitStep(x, "r", 1, "next", "a", "a", nil).p.(proto.SubmitParams).Speed == "", m.routeSpeed)

	// A broken state path must not lose the choice or mask the warning.
	t.Setenv(proto.EnvStateDir, filepath.Join(state, "tui.json"))
	m.setNativeSpeed(x, "fast")
	require.That(t, m.toast.level == levelWarning && m.preferredSpeed(fast) == "fast", m.toast)
}

func TestWorkingTurnLabel(t *testing.T) {
	start := time.Now()
	for i, want := range []string{"1 turn ·", "2 turns ·"} {
		got := workingText(view.Working{Started: start, Turn: i + 1}, start.Add(time.Second), true)
		require.That(t, strings.HasPrefix(got, want), got)
	}
}

func TestCodexAsyncUIAndStartupTitle(t *testing.T) {
	x := newTab()
	x.session, x.logicalID, x.ready = "h", "opaque", true
	m := &Model{daemonScope: daemonScope{cur: x, tabs: []*tab{x}}, answered: map[string]bool{}}
	m.recent = []proto.SessionSummary{{LogicalID: x.logicalID, NativeID: "native"}}
	require.That(t, m.tabName(x) != "opaque", "exposed logical id")
	m.running = []proto.SessionInfo{{LogicalID: "opaque", Session: "h", Title: "real title"}}
	require.That(t, m.tabName(x) == "real title", m.tabName(x))
	x.snapshot.Meta.Dialogs = []proto.Dialog{{Method: "select", ID: "q", BindingEpoch: 1, Title: "Where?", Options: []string{"A", "B"}}}
	m.syncDialogs()
	require.That(t, x.canAnswer() && len(x.ask.options) == 2 && x.ask.options[1].value == "B", "select not interactive")
}

func TestCodexHandoffReason(t *testing.T) {
	x := newTab()
	x.logicalID = "logical"
	m := &Model{daemonScope: daemonScope{cur: x, tabs: []*tab{x}}}
	step := m.submitStep(x, "pi", 2, "next", "continue", "continue", nil)
	m.operationUpdate(x, proto.OperationStatus{
		OperationID: step.r.op, LogicalID: x.logicalID, State: "failed",
		Reason: proto.HandoffRequired, Seq: 7,
	})
	require.That(t, x.editor.Value() == "continue" && strings.Contains(m.toast.text, "/handoff") && !strings.Contains(m.toast.text, "handoff_"), "cross-backend refusal did not explain /handoff", m.toast.text)
}

func TestCrossProjectTabTitles(t *testing.T) {
	m := &Model{conn: &client.Client{}, historyVersion: 2}
	m.opts.Cwd = "/mogu"
	a, b := m.addTab("/agent"), m.addTab("/agent")
	a.logicalID, b.logicalID = "one", "two"
	m.cur = a
	m.recent = []proto.SessionSummary{{LogicalID: "local", Name: "Current project"}}
	require.That(t, m.requestTabTitles() != nil, "missing title request")
	r := request{version: 2, titleTabs: map[string]int{"one": a.id, "two": b.id}}
	m.acceptTabTitles(r, []proto.SessionSummary{{LogicalID: "two", FirstMessage: "Second task"}, {LogicalID: "one", Name: "First task"}})
	require.That(t, m.tabName(a) == "First task" && m.tabName(b) == "Second task" && len(m.recent) == 1, "mixed title rows", m.tabName(a), m.tabName(b), m.recent)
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
	m := &Model{daemonScope: daemonScope{cur: x}, previews: map[string]*proto.ModelsPreviewResult{"": pv}}
	r, level := m.selectedRoute(x)
	require.That(t, r.RouteID == "original-id" && level == "high", r, level)
	pv.Routes = pv.Routes[:1]
	r, _ = m.selectedRoute(x)
	require.That(t, r.RouteID == "", "guessed same model on different instance")
	model, level := m.shownSettings(x)
	require.That(t, model.ID == "same" && level == "high", model, level)
}

func TestHandoffFailureHints(t *testing.T) {
	m := &Model{}
	require.That(t, failedBeforeWrite("unsupported_images") && strings.Contains(m.unsentReason("unsupported_images"), "accepts images"))
	require.That(t, failedBeforeWrite(proto.HandoffRequired) && strings.Contains(m.unsentReason(proto.HandoffRequired), "/handoff"))
	for reason, hint := range map[string]string{
		proto.HandoffCredentialMaterial: "sensitive data",
		proto.HandoffBudget:             "handoff limit",
		proto.HandoffUnextractableText:  "usable text",
		proto.HandoffUnverified:         "consistent history",
		proto.HandoffBusy:               "current turn",
		proto.HandoffEmpty:              "history",
	} {
		msg := m.handoffReason(reason, "")
		require.That(t, strings.Contains(msg, hint) && !strings.Contains(msg, "handoff_"), reason, msg)
	}
}
