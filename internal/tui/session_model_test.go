package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func startupSessionModel(t *testing.T) (*Model, request) {
	t.Helper()
	m := &Model{routes: true, logical: true, startup: true, conn: &client.Client{},
		opts:     Options{Cwd: "/agent", Keys: config.DefaultBindings()},
		previews: map[string]*proto.ModelsPreviewResult{"/agent": {DefaultRoute: "A", Routes: routeRowsFixture()}},
	}
	m.opts.Theme.Language = i18n.Chinese
	m.cur = m.addTab(m.opts.Cwd)
	info := proto.SessionInfo{Session: "h", LogicalID: "l", Cwd: "/mogu", Phase: proto.PhaseLive, Status: proto.StatusWorking, BindingEpoch: 1,
		SelectedRoute: "cx", ActiveRoute: "cx", SelectedThinking: "high"}
	m.acceptLive([]proto.SessionInfo{info})
	require.That(t, m.cur.session == "", "startup selected a live session")
	x := m.byHandle(info.Session)
	require.That(t, x != nil && x.subscribing, "live session not opened in the background")
	m.activate(x)
	require.That(t, m.cur == x, "live session not selectable")
	if got := ansi.Strip(m.inputFooter(x, 100, 20)); strings.Contains(got, "选择模型") {
		t.Fatal(got)
	}
	s := proto.Snapshot{Revision: 1, Meta: proto.SessionMeta{SessionInfo: info, Thinking: "high"}}
	r := request{method: proto.MethodSessionSubscribe, tab: x.id, session: x.session}
	require.That(t, m.receive(client.Message{Tag: r, Frame: proto.Frame{Result: raw(s)}}) != nil && x.footer.loading && !(x.footer.pinned), "expected an automatic lookup with the model panel closed")
	if got := ansi.Strip(m.inputFooter(x, 100, 20)); !strings.Contains(got, "加载模型中") {
		t.Fatal(got)
	}
	return m, request{method: proto.MethodSessionModels, tab: x.id, session: x.session, epoch: x.epoch, action: actFooter, version: x.footer.version, model: info.SelectedRoute}
}

func TestStartupSessionModel(t *testing.T) {
	m, r := startupSessionModel(t)
	x := m.cur
	require.That(t, m.activate(x) == nil, "duplicate lookup while loading")
	rows := append(routeRowsFixture(), proto.ModelRoute{RouteID: "cx", Model: "gpt-6.3-astra", Provider: "codex", Available: true})
	m.receive(client.Message{Tag: r, Frame: proto.Frame{Result: raw(proto.ModelsResult{Routes: rows})}})
	got := ansi.Strip(m.inputFooter(x, 100, 20))
	require.That(t, strings.Contains(got, "gpt-6.3-astra high") && !(x.footer.pinned), got)
	require.That(t, m.activate(x) == nil && event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: 2, Meta: &x.snapshot.Meta}) == nil, "repeated lookup for known route")
}

func TestStartupSessionModelRebind(t *testing.T) {
	m, old := startupSessionModel(t)
	x := m.cur
	meta := x.meta()
	meta.BindingEpoch++
	meta.SelectedRoute = "next"
	require.That(t, event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: 2, Meta: &meta}) != nil && x.footer.loading, "missing lookup after handoff")
	m.receive(client.Message{Tag: old, Frame: proto.Frame{Result: raw(proto.ModelsResult{Routes: routeRowsFixture()})}})
	require.That(t, x.footer.loading && x.footer.modelsFor == "", "stale binding replaced the new lookup")
}

func TestStartupSessionModelPreviewFallback(t *testing.T) {
	m, r := startupSessionModel(t)
	x := m.cur
	require.That(t, m.receive(client.Message{Tag: r, Frame: proto.Frame{Result: raw(proto.ModelsResult{Routes: routeRowsFixture()})}}) != nil && x.footer.previewing, "incomplete live directory should trigger a project preview")
	pv := proto.ModelsPreviewResult{DefaultRoute: "A", Routes: append(routeRowsFixture(), proto.ModelRoute{RouteID: "cx", Model: "astra"})}
	m.receive(client.Message{Tag: request{method: proto.MethodModelsPreview, tab: x.id, epoch: x.epoch, cwd: x.cwd, action: actFooter}, Frame: proto.Frame{Result: raw(pv)}})
	model, _ := m.shownSettings(x)
	require.That(t, model.ID == "astra" && !(x.footer.previewing), model)
}

func TestStartupSessionModelSelectionChanged(t *testing.T) {
	m, old := startupSessionModel(t)
	x := m.cur
	meta := x.meta()
	meta.SelectedRoute = "next"
	meta.SelectionVersion++
	event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: 2, Meta: &meta})
	conflict := &proto.Error{Code: proto.CodeUnavailable, Reason: "selection_conflict"}
	require.That(t, m.receive(client.Message{Tag: old, Frame: proto.Frame{Error: conflict}}) != nil && x.footer.loading && x.footer.version != old.version && !x.subscribing, "stale selection should refresh the model without resubscribing")
	next := old
	next.version, next.model = x.footer.version, meta.SelectedRoute
	m.receive(client.Message{Tag: next, Frame: proto.Frame{Error: &proto.Error{Code: proto.CodeUnavailable}}})
	require.That(t, x.footer.previewing && !x.footer.loading, "failed lookup did not fall back to project preview")
	pv := proto.ModelsPreviewResult{DefaultRoute: "A", Routes: routeRowsFixture()}
	r := request{method: proto.MethodModelsPreview, tab: x.id, epoch: x.epoch, cwd: x.cwd, action: actFooter}
	require.That(t, m.receive(client.Message{Tag: r, Frame: proto.Frame{Result: raw(pv)}}) == nil && !x.footer.previewing, "missing route caused repeated requests")
	got := ansi.Strip(m.inputFooter(x, 100, 20))
	require.That(t, strings.Contains(got, "模型未知"), got)
}

func TestLiveStartupRequestsOnlyFocusedModels(t *testing.T) {
	m, d := modelFixture(t)
	m.logical, m.routes = true, true
	info := proto.SessionInfo{Session: "first", LogicalID: "one", Cwd: "/mogu", Phase: proto.PhaseLive, Status: proto.StatusWorking, SelectedRoute: "cx", SelectedThinking: "high"}
	other := info
	other.Session, other.LogicalID = "second", "two"
	d.on(proto.MethodSessionSubscribe, func(f proto.Frame) (any, *proto.Error) {
		var ref proto.SessionRef
		if err := json.Unmarshal(f.Params, &ref); err != nil {
			return nil, &proto.Error{Code: proto.CodeBadRequest}
		}
		s := info
		if ref.Session == other.Session {
			s = other
		}
		return proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: s}}, nil
	})
	d.on(proto.MethodSessionModels, func(proto.Frame) (any, *proto.Error) {
		return proto.ModelsResult{Routes: []proto.ModelRoute{{RouteID: "cx", Model: "astra", Available: true, Thinking: []string{"high"}}}}, nil
	})
	drain(t, m, m.acceptLive([]proto.SessionInfo{info, other}))
	require.That(t, m.cur.session == "", "startup selected a live session")
	expect(t, d, proto.MethodSessionSubscribe, nil)
	expect(t, d, proto.MethodSessionSubscribe, nil)
	noRequest(t, d) // background tabs subscribe but do not look up models
	drain(t, m, m.activate(m.byHandle(info.Session)))
	var ref proto.SessionRef
	expect(t, d, proto.MethodSessionModels, &ref)
	require.That(t, ref.Session == info.Session && !m.cur.footer.pinned && strings.Contains(ansi.Strip(m.inputFooter(m.cur, 100, 20)), "astra high"), "wrong startup model", ref)
	noRequest(t, d)
	drain(t, m, m.activate(m.byHandle(other.Session)))
	expect(t, d, proto.MethodSessionModels, &ref)
	require.That(t, ref.Session == other.Session, "did not load the newly focused tab", ref)
	noRequest(t, d)
}
