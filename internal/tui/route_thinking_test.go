package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func thinkingFixture(t *testing.T) (*Model, *fakeDaemon, *tab) {
	t.Helper()
	m, d, x := boundFixture(t)
	m.info.Features = []string{proto.FeatureNativeHandoff}
	x.snapshot.Meta.Source, x.snapshot.Meta.ActiveRoute, x.snapshot.Meta.SelectedThinking = "pi", "A", "high"
	x.snapshot.Meta.Phase = proto.PhaseLive
	r := proto.ModelRoute{RouteID: "A", BackendID: "pi", Model: "astra", Available: true, Images: true, Thinking: []string{"low", "high", "xhigh"}}
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{r}}
	r.Thinking = []string{"low", "high"}
	d.on(proto.MethodSessionModels, func(proto.Frame) (any, *proto.Error) {
		return proto.ModelsResult{Routes: []proto.ModelRoute{r}}, nil
	})
	return m, d, x
}

func TestLiveThinkingReplacesProjectLevels(t *testing.T) {
	m, d, x := thinkingFixture(t)
	x.snapshot.Meta.Phase = proto.PhaseCold
	drain(t, m, m.activate(x))
	noRequest(t, d)
	meta := x.meta()
	meta.Phase = proto.PhaseLive
	cmd := event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: 1, Meta: &meta})
	press(t, m, key(tea.KeyTab, tea.ModShift))
	require.That(t, x.localThinking == "", "used preview while live levels were loading")
	drain(t, m, cmd)
	expect(t, d, proto.MethodSessionModels, nil)
	press(t, m, key(tea.KeyTab, tea.ModShift))
	require.That(t, x.localThinking == "low", "Shift+Tab used stale levels", x.localThinking)
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: 2, Meta: &meta}))
	noRequest(t, d)
}

func TestThinkingDraftRevalidatedAtCreation(t *testing.T) {
	m, d := modelFixture(t)
	m.routes = true
	x := m.cur
	r := proto.ModelRoute{RouteID: "A", BackendID: "pi", Model: "astra", Available: true, Thinking: []string{"xhigh"}}
	pv := &proto.ModelsPreviewResult{Current: routeModel(r), Thinking: "xhigh", Routes: []proto.ModelRoute{r}}
	m.previews[x.cwd] = pv
	m.chooseRoute(x, "A", "xhigh")
	pv.Routes[0].Thinking = []string{"low", "medium"}
	_, level := m.shownSettings(x)
	require.That(t, level == "medium", level)
	pv.Routes[0].Thinking = []string{"off", "low"}
	row := m.settingRow(x, false)
	require.That(t, row.index == -1 && row.enabled(), row)
	require.That(t, !strings.Contains(m.inputFooter(x, 100, 20), "xhigh"), "borrowed unsupported preview default")
	// Missing routes during a reload are not proof that a level is invalid.
	pv.Routes = nil
	_, level = m.selectedRoute(x)
	require.That(t, level == "xhigh", "lost selection during reload")
	r.Thinking = nil // known route offering no selectable levels
	pv.Routes = []proto.ModelRoute{r}
	d.on(proto.MethodSessionNew, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnavailable}
	})
	drain(t, m, m.create(x, "first"))
	var p proto.SessionNewParams
	expect(t, d, proto.MethodSessionNew, &p)
	require.That(t, p.RouteID == "A" && p.Thinking == "", p)
}

func TestThinkingRevalidatedBeforeBusySend(t *testing.T) {
	for _, native := range []bool{true, false} {
		m, d, x := thinkingFixture(t)
		if !native {
			m.info.Features = nil
		}
		x.snapshot.Meta.Busy, x.snapshot.Meta.Thinking, x.snapshot.Meta.SelectedThinking = true, "xhigh", "xhigh"
		x.snapshot.Meta.Intents = []string{"next", "steer", "followUp"}
		m.previews[x.cwd].Routes[0].Thinking = []string{"medium"}
		_, level := m.selectedRoute(x)
		require.That(t, level == "xhigh", "preview overrode a live selection")
		drain(t, m, m.fetchFooterModels(x))
		expect(t, d, proto.MethodSessionModels, nil)
		d.on(proto.MethodSessionSelectRoute, func(proto.Frame) (any, *proto.Error) {
			return proto.SelectionResult{SelectionVersion: 8}, nil
		})
		d.on(proto.MethodSessionSubmit, replyToSubmit("queued", ""))
		x.editor.SetValue("next")
		drain(t, m, m.send(false))
		if !native {
			var p proto.SelectRouteParams
			expect(t, d, proto.MethodSessionSelectRoute, &p)
			require.That(t, p.Thinking == "high" && p.RouteID == "A", p)
		}
		var p proto.SubmitParams
		expect(t, d, proto.MethodSessionSubmit, &p)
		require.That(t, p.Intent == "next" && p.LocalRoute == native, p)
		if native {
			require.That(t, p.Thinking == "high", p)
		} else {
			require.That(t, p.ExpectedSelectionVersion != nil && *p.ExpectedSelectionVersion == 8, p)
		}
		require.That(t, x.snapshot.Meta.SelectedThinking == "xhigh", "changed shared snapshot")
	}
}

func TestLiveThinkingDropsOldModelLookup(t *testing.T) {
	m, old := startupSessionModel(t)
	x := m.cur
	meta := x.meta()
	meta.Model = view.ModelInfo{Provider: "test", ID: "astra"}
	cmd := event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: 2, Meta: &meta})
	require.That(t, cmd != nil && x.footer.version != old.version, "missing lookup for new model")
	stale := proto.ModelsResult{Routes: []proto.ModelRoute{{RouteID: old.model, Thinking: []string{"xhigh"}}}}
	m.receive(client.Message{Tag: old, Frame: proto.Frame{Result: raw(stale)}})
	require.That(t, x.footer.loading && x.footer.modelsFor == "", "old model replaced the new lookup")
}

func TestUnsupportedThinkingRestoresAndRefreshes(t *testing.T) {
	for _, mode := range []string{"refusal", "receipt"} {
		t.Run(mode, func(t *testing.T) {
			m, d, x := thinkingFixture(t)
			x.footer.modelsFor, x.footer.models.Routes = x.session, m.previews[x.cwd].Routes
			press(t, m, key(tea.KeyTab, tea.ModShift))
			require.That(t, x.localThinking == "xhigh", "expected the stale choice")
			if mode == "receipt" {
				d.on(proto.MethodSessionSubmit, replyToSubmit("failed", "unsupported_thinking"))
			} else {
				d.on(proto.MethodSessionSubmit, func(proto.Frame) (any, *proto.Error) {
					return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "unsupported_thinking"}
				})
			}
			const draft = "keep [image1]"
			x.editor.SetValue(draft)
			x.images = []view.Image{imgA}
			drain(t, m, m.send(false))
			require.That(t, req(t, d).Method == proto.MethodSessionSubmit && req(t, d).Method == proto.MethodSessionModels, "expected submit then refresh")
			require.That(t, x.editor.Value() == draft && slices.Equal(x.images, []view.Image{imgA}) && x.echo == nil && !x.sending, "input not restored")
			require.That(t, strings.Contains(m.toast.text, "草稿已恢复") && strings.Contains(m.toast.text, "/model") && strings.Contains(m.toast.text, "思考档位"), m.toast.text)
			require.That(t, x.localRoute == "A" && x.localThinking == "xhigh" && !slices.Contains(m.thinkingLevels(x), "xhigh"), "changed choice or kept stale levels")
			row := m.settingRow(x, false)
			require.That(t, row.index >= 0 && row.values[row.index] == "high", row)
			noRequest(t, d)

			// Only a new send may use the fallback, never an automatic retry.
			d.on(proto.MethodSessionSubmit, replyToSubmit("accepted", ""))
			drain(t, m, m.send(false))
			var p proto.SubmitParams
			expect(t, d, proto.MethodSessionSubmit, &p)
			require.That(t, p.Thinking == "high" && p.Text == draft && slices.Equal(p.Images, []view.Image{imgA}), p)
		})
	}
}
