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
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func expectUsageRequest(t *testing.T, d *fakeDaemon, method, params string) {
	t.Helper()
	f := req(t, d)
	require.That(t, f.Method == method && string(f.Params) == params, f.Method, string(f.Params))
}

// The settings list right-aligns values. Check each label with its own value
// on the same screen row, independent of terminal width.
func mustShowUsage(t *testing.T, m *Model, parts ...string) {
	t.Helper()
	rows := strings.Split(screen(m), "\n")
	for i, row := range rows {
		rows[i] = strings.Join(strings.Fields(row), " ")
	}
	s := strings.Join(rows, "\n")
	for _, part := range parts {
		require.Thatf(t, strings.Contains(s, part), "screen lacks %q:\n%s", part, s)
	}
}

func TestUsageSettingsFromTabs(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	m.setInfo(proto.DaemonInfo{Hostname: "buildbox"})
	off := proto.UsageSettings{Available: true, Sources: []proto.UsageSource{}}
	on := proto.UsageSettings{Available: true, Enabled: true, Sources: []proto.UsageSource{
		{InstanceID: "east", Provider: "codex", Item: "weekly", Label: "Weekly", Enabled: true},
		{InstanceID: "west", Provider: "codex", Item: "weekly", Label: "Weekly", Enabled: true},
	}}
	d.on(proto.MethodUsageSettings, func(proto.Frame) (any, *proto.Error) { return off, nil })
	d.on(proto.MethodUsageSetEnabled, func(proto.Frame) (any, *proto.Error) {
		return proto.UsageSettings{Available: true, Enabled: true, Sources: []proto.UsageSource{}}, nil
	})
	d.on(proto.MethodUsageSetSource, func(proto.Frame) (any, *proto.Error) {
		v := on
		v.Sources = []proto.UsageSource{on.Sources[1], on.Sources[0]}
		v.Sources[0].Enabled = false
		return v, nil
	})
	drain(t, m, event(m, proto.EventUsageSettingsChanged, struct{}{}))
	openSetting(t, m)
	mustContain(t, m, "Quota", "Plugins")
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyTab))
	mustShowUsage(t, m, "▎ [ ] Track quota", "All clients", "buildbox", "automatically")
	expectUsageRequest(t, d, "usage.settings", `{}`)
	press(t, m, key(tea.KeyEnter))
	expectUsageRequest(t, d, "usage.setEnabled", `{"enabled":true}`)
	mustShowUsage(t, m, "[✓] Track quota", "No sources yet", "automatically")
	d.on(proto.MethodUsageSettings, func(proto.Frame) (any, *proto.Error) { return on, nil })
	drain(t, m, event(m, proto.EventUsageSettingsChanged, struct{}{}))
	expectUsageRequest(t, d, "usage.settings", `{}`)
	mustShowUsage(t, m, "[✓] Track quota", "[✓] east · Weekly", "[✓] west · Weekly")
	press(t, m, key(tea.KeyUp))
	mustContain(t, m, "Quota source", "weekly / west / codex")
	_, old := m.renderPopup(m.top(), 100, 24)
	press(t, m, key(tea.KeyEnter))
	expectUsageRequest(t, d, "usage.setSource", `{"instanceId":"west","provider":"codex","item":"weekly","enabled":false}`)
	mustShowUsage(t, m, "▎ [ ] west · Weekly", "[✓] east · Weekly")
	// A click on the old frame must not toggle east after the reordering.
	drain(t, m, m.popupClick(m.top(), old, old.optionLeft, old.optionY+3))
	noQueuedRequest(t, d)
	d.on(proto.MethodUsageSetEnabled, func(proto.Frame) (any, *proto.Error) { return off, nil })
	press(t, m, key(tea.KeyUp), key(tea.KeyEnter))
	expectUsageRequest(t, d, "usage.setEnabled", `{"enabled":false}`)
	mustShowUsage(t, m, "▎ [ ] Track quota")
	mustNotContain(t, m, "Weekly")
	d.on(proto.MethodUsageSettings, func(proto.Frame) (any, *proto.Error) { return on, nil })
	drain(t, m, event(m, proto.EventUsageSettingsChanged, struct{}{}))
	expectUsageRequest(t, d, "usage.settings", `{}`)
	mustShowUsage(t, m, "▎ [✓] Track quota", "[✓] west · Weekly")
	d.on(proto.MethodPluginsList, fixedReply(proto.PluginList{}, nil))
	press(t, m, key(tea.KeyTab))
	expect(t, d, proto.MethodPluginsList, nil)
	mustContain(t, m, "No plugins found")
	drain(t, m, event(m, proto.EventUsageSettingsChanged, struct{}{}))
	noQueuedRequest(t, d)
}

func TestUsageSettingsSourceDisappears(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	m.setInfo(proto.DaemonInfo{Hostname: "buildbox"})
	snapshot := proto.UsageSettings{Available: true, Enabled: true, Sources: []proto.UsageSource{
		{InstanceID: "east", Provider: "codex", Item: "week", Label: "Weekly", Enabled: true},
	}}
	d.on(proto.MethodUsageSettings, func(proto.Frame) (any, *proto.Error) { return snapshot, nil })
	typeText(t, m, "/setting quota")
	press(t, m, key(tea.KeyEnter), key(tea.KeyUp))
	expectUsageRequest(t, d, "usage.settings", `{}`)
	mustShowUsage(t, m, "▎ [✓] east · Weekly")
	d.on(proto.MethodUsageSettings, func(proto.Frame) (any, *proto.Error) {
		return proto.UsageSettings{Available: true, Enabled: true, Sources: []proto.UsageSource{}}, nil
	})
	for range 2 {
		drain(t, m, event(m, proto.EventUsageSettingsChanged, struct{}{}))
		expectUsageRequest(t, d, "usage.settings", `{}`)
		press(t, m, key(tea.KeyEnter))
		noQueuedRequest(t, d)
		mustShowUsage(t, m, "[✓] Track quota", "▎ Source removed")
	}
	d.on(proto.MethodUsageSetEnabled, func(proto.Frame) (any, *proto.Error) {
		return proto.UsageSettings{Available: true, Sources: []proto.UsageSource{}}, nil
	})
	press(t, m, key(tea.KeyDown))
	press(t, m, key(tea.KeyEnter))
	expectUsageRequest(t, d, "usage.setEnabled", `{"enabled":false}`)
	mustShowUsage(t, m, "▎ [ ] Track quota")
	noQueuedRequest(t, d)
}

func TestUsageSettingsNarrowWindows(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	m.setInfo(proto.DaemonInfo{Hostname: "box"})
	v := proto.UsageSettings{Available: true, Enabled: true, Sources: []proto.UsageSource{
		{InstanceID: "codex", Provider: "openai-codex", Item: "codex.primary", Label: "codex-codex-5h", Enabled: true},
		{InstanceID: "codex", Provider: "openai-codex", Item: "codex.secondary", Label: "codex-codex-7d", Enabled: true},
	}}
	d.on(proto.MethodUsageSettings, func(proto.Frame) (any, *proto.Error) { return v, nil })
	openSetting(t, m)
	press(t, m, key(tea.KeyTab), key(tea.KeyDown))
	checkGeometry(t, m, 32, 14)
	mustShowUsage(t, m, "▎ [✓] codex-codex-5h", "codex.primary")
	for _, width := range []int{32, 28, 11} {
		rows, g := m.renderPopup(m.top(), width, 9)
		row := rows[g.optionY+m.top().selected-g.first]
		require.Thatf(t, strings.Contains(row, paint("[✓] ", m.opts.Theme.Text)), "checkbox color at width %d: %q", width, row)
	}
	press(t, m, key(tea.KeyDown))
	mustShowUsage(t, m, "▎ [✓] codex-codex-7d", "codex.secondary")
}

func TestUsageSettingsTarget(t *testing.T) {
	for _, host := range []string{"buildbox", "production-west.example.internal"} {
		t.Run(host, func(t *testing.T) {
			m, d := wideFixture(t)
			m.setLanguage(i18n.English)
			m.setInfo(proto.DaemonInfo{Hostname: host})
			v := proto.UsageSettings{Available: true, Enabled: true, Sources: []proto.UsageSource{
				{InstanceID: "east", Provider: "codex", Item: "week", Label: "Weekly", Enabled: true},
			}}
			d.on(proto.MethodUsageSettings, func(proto.Frame) (any, *proto.Error) { return v, nil })
			d.on(proto.MethodUsageSetSource, func(proto.Frame) (any, *proto.Error) { return v, nil })
			openSetting(t, m)
			mustContain(t, m, "Quota", "Plugins")
			// A preceding group's frame is not evidence the target was shown.
			press(t, m, key(tea.KeyTab), key(tea.KeyUp), key(tea.KeyEnter))
			expectUsageRequest(t, d, "usage.settings", `{}`)
			noQueuedRequest(t, d)
			// The editor takes five rows; the popup has 32×9 available.
			checkGeometry(t, m, 32, 14)
			mustShowUsage(t, m, "▎ [✓] east · Weekly", "week / east / codex")
			g := m.lay.popup
			require.That(t, g.w == 30 && g.h == 9, g.w, g.h)
			before := screen(m)
			clickAt(t, m, m.lay.mainX+g.x+g.optionLeft, g.y+g.optionY)
			if host == "buildbox" {
				expectUsageRequest(t, d, "usage.setSource", `{"instanceId":"east","provider":"codex","item":"week","enabled":false}`)
				require.Thatf(t, strings.Contains(before, host), "wrote without visible target:\n%s", before)
			} else {
				noQueuedRequest(t, d)
				mustContain(t, m, "Enlarge")
				press(t, m, key(tea.KeyEnter), key(tea.KeyDown))
				mustShowUsage(t, m, "▎ [✓] Track quota", "Enlarge")
				press(t, m, key(tea.KeyEnter), key(tea.KeyUp))
			}
			noQueuedRequest(t, d)
			checkGeometry(t, m, 120, 36)
			mustContain(t, m, host, "All clients", "Quota source")
			press(t, m, key(tea.KeyEnter))
			expectUsageRequest(t, d, "usage.setSource", `{"instanceId":"east","provider":"codex","item":"week","enabled":false}`)
			noQueuedRequest(t, d)
		})
	}
}

func TestUsageSettingsReadOnlyAndScroll(t *testing.T) {
	m, d := wideFixture(t)
	m.setInfo(proto.DaemonInfo{})
	v := proto.UsageSettings{Enabled: true}
	for i := range 20 {
		v.Sources = append(v.Sources, proto.UsageSource{InstanceID: "pi" + itoa(i), Label: "周额", Provider: "p", Item: "week", Enabled: true})
	}
	d.on(proto.MethodUsageSettings, func(proto.Frame) (any, *proto.Error) { return v, nil })
	typeText(t, m, "/setting quota")
	press(t, m, key(tea.KeyEnter))
	mustShowUsage(t, m, "[✓] 额度跟踪", "不可用", "只读", "--no-plan-usage")
	expectUsageRequest(t, d, "usage.settings", `{}`)
	press(t, m, key(tea.KeyEnter), key(tea.KeyUp), key(tea.KeyEnter))
	for _, size := range [][2]int{{100, 24}, {44, 12}, {32, 9}} {
		rows, g := m.renderPopup(m.top(), size[0], size[1])
		for _, row := range rows {
			require.That(t, ansi.StringWidth(row) == g.w, size, row)
		}
		s := ansi.Strip(strings.Join(rows, "\n"))
		require.That(t, strings.Contains(strings.Join(strings.Fields(ansi.Strip(rows[g.optionY+g.rows-1])), " "), "▎ [✓] pi19 · 周额") && strings.Contains(s, "只读"), size, s)
		drain(t, m, m.popupClick(m.top(), g, g.optionLeft, g.optionY+g.rows-1))
	}
	noQueuedRequest(t, d)
	noQueuedRequest(t, d)
}

func TestUsageSettingsInvalidationAndVisitOwnership(t *testing.T) {
	m, d := wideFixture(t)
	m.setInfo(proto.DaemonInfo{})
	v := proto.UsageSettings{Available: true, Sources: []proto.UsageSource{}}
	d.on(proto.MethodUsageSettings, func(proto.Frame) (any, *proto.Error) { return v, nil })
	d.on(proto.MethodUsageSetEnabled, func(proto.Frame) (any, *proto.Error) {
		return proto.UsageSettings{Available: true, Enabled: true, Sources: []proto.UsageSource{}}, nil
	})
	typeText(t, m, "/setting quota")
	press(t, m, key(tea.KeyEnter))
	mustShowUsage(t, m, "[ ] 额度跟踪")
	expectUsageRequest(t, d, "usage.settings", `{}`)
	write := m.update(key(tea.KeyEnter))
	for range 2 {
		drain(t, m, event(m, proto.EventUsageSettingsChanged, struct{}{}))
	}
	drain(t, m, write)
	expectUsageRequest(t, d, "usage.setEnabled", `{"enabled":true}`)
	expectUsageRequest(t, d, "usage.settings", `{}`)
	mustShowUsage(t, m, "[ ] 额度跟踪")
	old := event(m, proto.EventUsageSettingsChanged, struct{}{})
	press(t, m, key(tea.KeyTab, tea.ModShift))
	current := m.update(key(tea.KeyTab))
	drain(t, m, old)
	expectUsageRequest(t, d, "usage.settings", `{}`)
	mustContain(t, m, "加载中")
	drain(t, m, event(m, proto.EventUsageSettingsChanged, struct{}{}))
	drain(t, m, current)
	for range 2 {
		expectUsageRequest(t, d, "usage.settings", `{}`)
	}
	mustShowUsage(t, m, "[ ] 额度跟踪")
	d.on(proto.MethodUsageSetEnabled, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeBusy, Message: "secret"}
	})
	press(t, m, key(tea.KeyEnter))
	expectUsageRequest(t, d, "usage.setEnabled", `{"enabled":true}`)
	mustContain(t, m, "更改未确认")
	mustNotContain(t, m, "secret")
	press(t, m, key('r'))
	expectUsageRequest(t, d, "usage.settings", `{}`)
	gen := m.generation
	m.dropConnection()
	drain(t, m, m.update(wireMsg{gen: gen, Message: client.Message{Frame: proto.Frame{Event: proto.EventUsageSettingsChanged}}}))
	mustNotContain(t, m, "额度跟踪")
	noQueuedRequest(t, d)
}

func TestUsageSettingsSourceIdentity(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	m.setInfo(proto.DaemonInfo{Hostname: "buildbox"})
	sources := []proto.UsageSource{
		{InstanceID: "pi", Provider: "codex", Item: "codex", Label: "pi-codex", Enabled: true},
		{InstanceID: "pi", Provider: "anthropic", Item: "claude", Label: "pi-claude", Enabled: true},
		{InstanceID: "pi", Provider: "anthropic", Item: "fable", Label: "pi-fable"},
		{InstanceID: "codex", Provider: "codex", Item: "codex", Label: "codex-codex", Enabled: true},
	}
	settings := proto.UsageSettings{Available: true, Enabled: true, Sources: slices.Clone(sources)}
	d.on(proto.MethodUsageSettings, func(proto.Frame) (any, *proto.Error) { return settings, nil })
	d.on(proto.MethodUsageSetSource, func(f proto.Frame) (any, *proto.Error) {
		v, _ := decode[proto.UsageSetSourceParams](f.Params)
		for i, s := range settings.Sources {
			if s.InstanceID == v.InstanceID && s.Provider == v.Provider && s.Item == v.Item {
				settings.Sources[i].Enabled = v.Enabled
			}
		}
		return settings, nil
	})
	drain(t, m, m.openSettings("quota"))
	expectUsageRequest(t, d, "usage.settings", `{}`)
	p := m.top()
	_, preview := m.renderPopup(p, 100, 24)
	drain(t, m, m.popupClick(p, preview, preview.optionLeft, preview.optionY+2))
	expectUsageRequest(t, d, "usage.setSource", `{"instanceId":"pi","provider":"anthropic","item":"claude","enabled":false}`)
	rows, g := m.renderPopup(p, 100, 24)
	require.That(t, g.rows == 5 && len(p.options) == 5, g, p.options)
	for i, state := range []string{"[✓]", "[ ]", "[ ]", "[✓]"} {
		row := ansi.Cut(ansi.Strip(rows[g.optionY+1+i]), g.optionLeft, g.optionRight)
		require.That(t, strings.TrimSpace(strings.TrimPrefix(row, "▎")) == state+" "+sources[i].Label, row)
	}
	press(t, m, key(tea.KeyUp), key(tea.KeyUp))
	mustContain(t, m, "All clients", "Track quota")
	for range 3 {
		hit := m.lay.popup
		m.wheel(tea.Mouse{X: m.lay.mainX + hit.x + hit.optionLeft, Y: hit.y + hit.optionY, Button: tea.MouseWheelDown})
	}
	mustContain(t, m, "▎ [ ] pi-fable", "Quota source", "fable / pi / anthropic")
	write := m.update(key(tea.KeyEnter))
	mustContain(t, m, "Syncing")
	press(t, m, key(tea.KeyEnter), key('r'))
	drain(t, m, event(m, proto.EventUsageSettingsChanged, struct{}{}))
	noQueuedRequest(t, d)
	drain(t, m, write)
	expectUsageRequest(t, d, "usage.setSource", `{"instanceId":"pi","provider":"anthropic","item":"fable","enabled":true}`)
	expectUsageRequest(t, d, "usage.settings", `{}`)
	o, _ := p.chosen()
	require.That(t, o.label == "pi-fable" && p.options[2].label == "pi-claude", p.options)
	mustContain(t, m, "▎ [✓] pi-fable", "[ ] pi-claude")
	noQueuedRequest(t, d)

	// Reorder sources, rename the selected row and change its state.
	// A matching item on a different provider or instance must not steal focus.
	_, stale := m.renderPopup(p, 100, 24)
	moved := sources[2]
	moved.Label = "\x1b[31mrenamed\x1b[0m"
	a, b := moved, moved
	a.InstanceID, b.Provider = "elsewhere", "other"
	updated := proto.UsageSettings{Available: true, Enabled: true, Sources: []proto.UsageSource{a, b, sources[1], moved}}
	d.on(proto.MethodUsageSettings, fixedReply(updated, nil))
	drain(t, m, event(m, proto.EventUsageSettingsChanged, struct{}{}))
	expectUsageRequest(t, d, "usage.settings", `{}`)
	o, _ = p.chosen()
	require.That(t, o.data == moved && o.label == "pi · renamed", o)
	mustContain(t, m, "▎ [ ] pi · renamed")
	drain(t, m, m.popupClick(p, stale, stale.optionLeft, stale.optionY+3))
	noQueuedRequest(t, d)
}

func TestUsageSettingsSourceScrollingAndFailure(t *testing.T) {
	m, d := wideFixture(t)
	m.setInfo(proto.DaemonInfo{Hostname: "box"})
	v := proto.UsageSettings{Available: true, Enabled: true}
	for i := range 15 {
		v.Sources = append(v.Sources, proto.UsageSource{
			InstanceID: "remote", Provider: "provider", Item: itoa(i), Label: "remote-" + itoa(i), Enabled: true,
		})
	}
	d.on(proto.MethodUsageSettings, fixedReply(v, nil))
	d.on(proto.MethodUsageSetSource, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeBusy, Message: "secret"}
	})
	drain(t, m, m.openSettings("quota"))
	press(t, m, key(tea.KeyUp))
	expectUsageRequest(t, d, "usage.settings", `{}`)
	p := m.top()
	for _, size := range [][2]int{{100, 24}, {70, 12}, {38, 16}, {32, 9}} {
		rows, g := m.renderPopup(p, size[0], size[1])
		for _, row := range rows {
			require.That(t, ansi.StringWidth(row) == g.w, size, row)
		}
		last := ansi.Strip(rows[g.optionY+g.rows-1])
		require.That(t, g.first+g.rows == 16 && strings.Contains(last, "▎ [✓] remote-14"), size, g, last)
		require.That(t, strings.Contains(ansi.Strip(strings.Join(rows, "\n")), "额度来源"), size, rows)
	}
	_, g := m.renderPopup(p, 32, 9)
	drain(t, m, m.popupClick(p, g, g.optionLeft, g.optionY+g.rows-1))
	expectUsageRequest(t, d, "usage.setSource", `{"instanceId":"remote","provider":"provider","item":"14","enabled":false}`)
	mustContain(t, m, "更改未确认")
	mustNotContain(t, m, "secret")
	press(t, m, key('r'))
	expectUsageRequest(t, d, "usage.settings", `{}`)
	mustShowUsage(t, m, "box", "[✓] remote-0")
	noQueuedRequest(t, d)
}
