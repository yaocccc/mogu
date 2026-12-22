package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func forwardFixture(t *testing.T, commands ...proto.Command) (*Model, *fakeDaemon, *tab) {
	t.Helper()
	m, d := modelFixture(t)
	m.setPluginCommands([]string{"code-fast.fast", "tools.check"})
	d.on(proto.MethodSessionCommands, fixedReply(proto.CommandsResult{Commands: commands}, nil))
	d.on(proto.MethodPluginsRun, fixedReply(proto.PluginRunResult{ForwardNative: true}, nil))
	return m, d, focusCommands(t, m, d, "a")
}

func TestPluginForwardWithoutGrant(t *testing.T) {
	m, d := modelFixture(t)
	m.setPluginCommands([]string{"code-fast.fast"})
	d.on(proto.MethodPluginsRun, fixedReply(proto.PluginRunResult{ForwardNative: true}, nil))
	x := focusLive(t, m, d, "a")
	require.That(t, !x.actions().Commands)
	typeText(t, m, "/fast normal")
	press(t, m, key(tea.KeyEnter))
	nextParams[proto.PluginRunParams](t, d, proto.MethodPluginsRun)
	p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
	require.That(t, p.Session == "a" && p.Text == "/fast normal" && p.LiveOnly && !p.LocalRoute, p)
	noQueuedRequest(t, d)
}

func TestPluginForwardNative(t *testing.T) {
	for _, tc := range []struct{ draft, name, args, text, intent string }{
		{"/plugin:code-fast.fast   ultrafast  ", "code-fast.fast", "ultrafast", "/fast ultrafast", "steer"},
		{"/code-fast.fast normal", "code-fast.fast", "normal", "/fast normal", "followUp"},
		{"/fast", "code-fast.fast", "", "/fast", "steer"},
		{"/tools.check  a  b", "tools.check", "a  b", "/check a  b", "steer"},
	} {
		t.Run(tc.draft, func(t *testing.T) {
			m, d, x := forwardFixture(t, proto.Command{Name: "fast", Source: "extension"}, proto.Command{Name: "check", Source: "extension"})
			patchMeta(t, m, "a", func(s *proto.SessionMeta) { s.Intents = []string{"steer", "followUp"} })
			typeText(t, m, tc.draft)
			if tc.intent == "followUp" {
				drain(t, m, m.send(true))
			} else {
				press(t, m, key(tea.KeyEnter))
			}
			r := nextParams[proto.PluginRunParams](t, d, proto.MethodPluginsRun)
			require.That(t, r.Name == tc.name && r.Args == tc.args && r.Session == "a" && r.BindingEpoch != nil && *r.BindingEpoch == x.epoch, r)
			p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
			require.That(t, p.Session == "a" && p.Text == tc.text && p.OperationID != "" && len(p.Images) == 0, p)
			require.That(t, p.LiveOnly && !p.LocalRoute && p.Speed == "" && p.Thinking == "", p)
			require.That(t, p.Intent == tc.intent && p.RouteID == x.meta().ActiveRoute && p.ExpectedSelectionVersion != nil && *p.ExpectedSelectionVersion == x.meta().SelectionVersion, p)
			require.That(t, x.editor.Value() == "" && !x.sending)
			noQueuedRequest(t, d)
		})
	}
}

func TestPluginForwardRefused(t *testing.T) {
	const draft = "/code-fast.fast   fast"
	for _, mode := range []string{"draft", "cold", "read-only", "handoff", "selected-route", "intent", "notify", "editor", "open"} {
		t.Run(mode, func(t *testing.T) {
			m, d, x := forwardFixture(t)
			result := proto.PluginRunResult{ForwardNative: true}
			switch mode {
			case "draft":
				x = m.addTab("/other")
				m.cur = x
			case "cold":
				patchMeta(t, m, "a", func(s *proto.SessionMeta) { s.Phase = proto.PhaseCold })
				nextParams[proto.ModelsPreviewParams](t, d, proto.MethodModelsPreview)
			case "read-only":
				patchMeta(t, m, "a", func(s *proto.SessionMeta) { s.ReadOnly = true })
			case "handoff":
				x.localRoute = "other"
			case "selected-route":
				x.snapshot.Meta.SelectedRoute = "other"
			case "intent":
				x.snapshot.Meta.Intents = []string{"followUp"}
			case "notify":
				result.Notify = "unexpected"
			case "editor":
				result.Editor = "/other"
			case "open":
				result.Open = &view.PluginView{}
			}
			d.on(proto.MethodPluginsRun, fixedReply(result, nil))
			typeText(t, m, draft)
			press(t, m, key(tea.KeyEnter))
			nextParams[proto.PluginRunParams](t, d, proto.MethodPluginsRun)
			noQueuedRequest(t, d)
			require.That(t, x.editor.Value() == draft && m.toast.level == levelWarning, x.editor.Value(), m.toast)
		})
	}
}

func TestPluginForwardStale(t *testing.T) {
	const draft = "/fast normal"
	for _, mode := range []string{"edited", "cleared", "image", "paste", "tab", "session", "thinking", "initial-thinking", "epoch", "route", "initial-route", "manual", "unloaded", "later-command"} {
		t.Run(mode, func(t *testing.T) {
			m, d, x := forwardFixture(t, proto.Command{Name: "fast", Source: "extension"})
			if mode == "initial-route" {
				x.localRoute = "other"
			}
			if mode == "initial-thinking" {
				x.localRoute, x.localThinking = x.meta().ActiveRoute, "high"
			}
			typeText(t, m, draft)
			if mode == "manual" {
				drain(t, m, m.runPlugin("code-fast.fast", "normal"))
				nextParams[proto.PluginRunParams](t, d, proto.MethodPluginsRun)
				noQueuedRequest(t, d)
				require.That(t, x.editor.Value() == "" && m.toast.level != levelWarning)
				return
			}
			cmd := m.update(key(tea.KeyEnter))
			want := draft
			switch mode {
			case "edited":
				want = "newer"
				typeText(t, m, want)
			case "cleared":
				press(t, m, key('x'), key(tea.KeyBackspace))
				want = ""
			case "image":
				x.images = []view.Image{{Data: "image"}}
				want = ""
			case "paste":
				x.pasting++
				want = ""
			case "tab":
				m.cur = m.addTab("/other")
			case "session":
				x.session = "b"
				want = ""
			case "thinking":
				require.That(t, x.meta().SelectedThinking == "medium")
				x.localRoute, x.localThinking = x.meta().ActiveRoute, "high"
			case "initial-thinking":
				x.localRoute, x.localThinking = "", ""
			case "epoch":
				patchMeta(t, m, "a", func(s *proto.SessionMeta) { s.BindingEpoch++ })
				nextParams[proto.SessionRef](t, d, proto.MethodSessionModels)
				want = "" // a rebind retires the entire plugin reply
			case "route":
				x.localRoute = "other"
			case "initial-route":
				x.localRoute = ""
			case "unloaded":
				m.setPluginCommands(nil)
			case "later-command":
				typeText(t, m, "/tools.check")
				m.update(key(tea.KeyEnter)) // leave the later request pending
				want = ""
			}
			drain(t, m, cmd)
			nextParams[proto.PluginRunParams](t, d, proto.MethodPluginsRun)
			noQueuedRequest(t, d)
			require.That(t, x.editor.Value() == want, x.editor.Value())
			if mode == "thinking" || mode == "initial-thinking" {
				require.That(t, m.toast.level == levelWarning && x.snapshot.Meta.SelectedThinking == "medium", m.toast)
			}
		})
	}
}

func TestPluginForwardSubmitReceipt(t *testing.T) {
	for _, code := range []string{proto.CodeReadOnly, proto.CodeUnknown} {
		t.Run(code, func(t *testing.T) {
			m, d, x := forwardFixture(t, proto.Command{Name: "fast", Source: "prompt"})
			// Neither a mismatched catalog nor a local speed preference applies.
			r := proto.ModelRoute{RouteID: x.meta().ActiveRoute, BackendID: "other", Available: true, Speeds: []string{"fast"}}
			x.footer.modelsFor, x.footer.models.Routes = x.session, []proto.ModelRoute{r}
			m.speedPrefs()[m.thinkingKey(r)] = "fast"
			require.That(t, m.submitSpeed(x, r.RouteID, "next") == "fast")
			d.on(proto.MethodSessionSubmit, fixedReply(nil, &proto.Error{Code: code}))
			const draft = "/plugin:code-fast.fast   normal"
			typeText(t, m, draft)
			press(t, m, key(tea.KeyEnter))
			nextParams[proto.PluginRunParams](t, d, proto.MethodPluginsRun)
			p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
			require.That(t, p.Text == "/fast normal" && p.Intent == "next" && p.Speed == "" && p.LiveOnly && !p.LocalRoute, p)
			noQueuedRequest(t, d)
			if code == proto.CodeReadOnly {
				require.That(t, x.editor.Value() == draft, x.editor.Value())
			} else {
				require.That(t, x.editor.Value() == "" && x.uncertain[p.OperationID].draft == draft, x.uncertain)
			}
		})
	}
}
