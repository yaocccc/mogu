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
	t.Parallel()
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
	press(t, m, key(tea.KeyTab), key(tea.KeyTab))
	mustShowUsage(t, m, "▎ Track quota Off", "All clients", "buildbox", "automatically")
	expectUsageRequest(t, d, "usage.settings", `{}`)
	press(t, m, key(tea.KeyEnter))
	expectUsageRequest(t, d, "usage.setEnabled", `{"enabled":true}`)
	mustShowUsage(t, m, "Track quota On", "No sources yet", "automatically")
	d.on(proto.MethodUsageSettings, func(proto.Frame) (any, *proto.Error) { return on, nil })
	drain(t, m, event(m, proto.EventUsageSettingsChanged, struct{}{}))
	expectUsageRequest(t, d, "usage.settings", `{}`)
	mustShowUsage(t, m, "Track quota On", "east · Weekly On", "west · Weekly On")
	press(t, m, key(tea.KeyUp))
	mustContain(t, m, "Quota source", "weekly / west / codex")
	_, old := m.renderPopup(m.top(), 100, 24)
	press(t, m, key(tea.KeyEnter))
	expectUsageRequest(t, d, "usage.setSource", `{"instanceId":"west","provider":"codex","item":"weekly","enabled":false}`)
	mustShowUsage(t, m, "▎ west · Weekly Off", "east · Weekly On")
	// A click on the old frame must not toggle east after the reordering.
	drain(t, m, m.popupClick(m.top(), old, old.optionLeft, old.optionY+3))
	noQueuedRequest(t, d)
	d.on(proto.MethodUsageSetEnabled, func(proto.Frame) (any, *proto.Error) { return off, nil })
	press(t, m, key(tea.KeyUp), key(tea.KeyUp), key(tea.KeyEnter))
	expectUsageRequest(t, d, "usage.setEnabled", `{"enabled":false}`)
	mustShowUsage(t, m, "▎ Track quota Off")
	mustNotContain(t, m, "Weekly")
	d.on(proto.MethodUsageSettings, func(proto.Frame) (any, *proto.Error) { return on, nil })
	drain(t, m, event(m, proto.EventUsageSettingsChanged, struct{}{}))
	expectUsageRequest(t, d, "usage.settings", `{}`)
	mustShowUsage(t, m, "▎ Track quota On", "west · Weekly On")
	d.on(proto.MethodPluginsList, fixedReply(proto.PluginList{}, nil))
	press(t, m, key(tea.KeyRight))
	expect(t, d, proto.MethodPluginsList, nil)
	mustContain(t, m, "No plugins found")
	mustNotContain(t, m, "Dashboard · QUOTA")
	drain(t, m, event(m, proto.EventUsageSettingsChanged, struct{}{}))
	noQueuedRequest(t, d)
}

func TestUsageSettingsSourceDisappears(t *testing.T) {
	t.Parallel()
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
	mustShowUsage(t, m, "▎ east · Weekly On")
	d.on(proto.MethodUsageSettings, func(proto.Frame) (any, *proto.Error) {
		return proto.UsageSettings{Available: true, Enabled: true, Sources: []proto.UsageSource{}}, nil
	})
	for range 2 {
		drain(t, m, event(m, proto.EventUsageSettingsChanged, struct{}{}))
		expectUsageRequest(t, d, "usage.settings", `{}`)
		press(t, m, key(tea.KeyEnter))
		noQueuedRequest(t, d)
		mustShowUsage(t, m, "Track quota On", "▎ Source removed")
	}
	d.on(proto.MethodUsageSetEnabled, func(proto.Frame) (any, *proto.Error) {
		return proto.UsageSettings{Available: true, Sources: []proto.UsageSource{}}, nil
	})
	press(t, m, key(tea.KeyDown))
	mustShowUsage(t, m, "▎ Track quota On")
	press(t, m, key(tea.KeyEnter))
	expectUsageRequest(t, d, "usage.setEnabled", `{"enabled":false}`)
	mustShowUsage(t, m, "▎ Track quota Off")
	noQueuedRequest(t, d)
}

func TestUsageSettingsNarrowWindows(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	m.setInfo(proto.DaemonInfo{Hostname: "box"})
	v := proto.UsageSettings{Available: true, Enabled: true, Sources: []proto.UsageSource{
		{InstanceID: "codex", Provider: "openai-codex", Item: "codex.primary", Label: "codex-codex-5h", Enabled: true},
		{InstanceID: "codex", Provider: "openai-codex", Item: "codex.secondary", Label: "codex-codex-7d", Enabled: true},
	}}
	d.on(proto.MethodUsageSettings, func(proto.Frame) (any, *proto.Error) { return v, nil })
	openSetting(t, m)
	press(t, m, key(tea.KeyTab), key(tea.KeyTab), key(tea.KeyDown), key(tea.KeyDown))
	checkGeometry(t, m, 32, 14)
	mustShowUsage(t, m, "▎ codex-codex-5h On", "codex.primary")
	press(t, m, key(tea.KeyDown))
	mustShowUsage(t, m, "▎ codex-codex-7d On", "codex.secondary")
}

func TestUsageSettingsTarget(t *testing.T) {
	t.Parallel()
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
			press(t, m, key(tea.KeyTab), key(tea.KeyTab), key(tea.KeyUp), key(tea.KeyEnter))
			expectUsageRequest(t, d, "usage.settings", `{}`)
			noQueuedRequest(t, d)
			// The editor takes five rows; the popup has 32×9 available.
			checkGeometry(t, m, 32, 14)
			mustShowUsage(t, m, "▎ east · Weekly On", "week / east / codex")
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
				mustShowUsage(t, m, "▎ Track quota On", "Enlarge")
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

func TestUsageSettingsDashboardDraft(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	m.setInfo(proto.DaemonInfo{PluginWidgets: []proto.PluginWidget{}})
	m.opts.Dashboard = config.DashboardLayout{{ID: "today"}, {ID: "meter:quota", Hidden: true}, {ID: "meter:build"}}.Normalized()
	d.on(proto.MethodUsageSettings, func(proto.Frame) (any, *proto.Error) {
		return proto.UsageSettings{Available: true, Sources: []proto.UsageSource{}}, nil
	})
	press(t, m, key('s', tea.ModCtrl))
	mustContain(t, m, "额度")
	press(t, m, key(tea.KeyRight), key(tea.KeyEnter), key(tea.KeyRight), key(tea.KeyDown))
	expectUsageRequest(t, d, "usage.settings", `{}`)
	mustShowUsage(t, m, "仅本机 TUI", "▎ 首页显示额度 隐藏")
	press(t, m, key(tea.KeyEnter))
	mustShowUsage(t, m, "▎ 首页显示额度 显示")
	got, _ := m.stateStore().ReadPreferences().DashboardPrefs()
	require.That(t, got.Enabled("today") && got.Enabled("meter:quota") && got[1].ID == "meter:quota" && got[2].ID == "meter:build", got)
	press(t, m, key(tea.KeyLeft), key('s', tea.ModCtrl))
	got, _ = m.stateStore().ReadPreferences().DashboardPrefs()
	require.That(t, !got.Enabled("today") && got.Enabled("meter:quota") && got.Enabled("meter:build"), got)
	noQueuedRequest(t, d)
}

func TestUsageSettingsReadOnlyAndScroll(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	m.setInfo(proto.DaemonInfo{})
	v := proto.UsageSettings{Enabled: true}
	for i := range 20 {
		v.Sources = append(v.Sources, proto.UsageSource{InstanceID: "pi" + itoa(i), Label: "周额", Provider: "p", Item: "week", Enabled: true})
	}
	d.on(proto.MethodUsageSettings, func(proto.Frame) (any, *proto.Error) { return v, nil })
	typeText(t, m, "/setting quota")
	press(t, m, key(tea.KeyEnter))
	mustShowUsage(t, m, "额度跟踪 开", "不可用", "只读", "--no-plan-usage")
	expectUsageRequest(t, d, "usage.settings", `{}`)
	press(t, m, key(tea.KeyEnter), key(tea.KeyUp), key(tea.KeyEnter))
	for _, size := range [][2]int{{100, 24}, {44, 12}, {32, 9}} {
		rows, g := m.renderPopup(m.top(), size[0], size[1])
		for _, row := range rows {
			require.That(t, ansi.StringWidth(row) == g.w, size, row)
		}
		s := ansi.Strip(strings.Join(rows, "\n"))
		require.That(t, strings.Contains(strings.Join(strings.Fields(ansi.Strip(rows[g.optionY+g.rows-1])), " "), "▎ pi19 · 周额 开") && strings.Contains(s, "只读"), size, s)
		drain(t, m, m.popupClick(m.top(), g, g.optionLeft, g.optionY+g.rows-1))
	}
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyDown), key(tea.KeyDown))
	mustShowUsage(t, m, "▎ 首页显示额度 显示")
	press(t, m, key(tea.KeyEnter))
	mustShowUsage(t, m, "▎ 首页显示额度 隐藏", "仅本机 TUI")
	got, _ := m.stateStore().ReadPreferences().DashboardPrefs()
	require.That(t, !got.Enabled("meter:quota"), got)
	noQueuedRequest(t, d)
}

func TestUsageSettingsInvalidationAndVisitOwnership(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	m.setInfo(proto.DaemonInfo{})
	v := proto.UsageSettings{Available: true, Sources: []proto.UsageSource{}}
	d.on(proto.MethodUsageSettings, func(proto.Frame) (any, *proto.Error) { return v, nil })
	d.on(proto.MethodUsageSetEnabled, func(proto.Frame) (any, *proto.Error) {
		return proto.UsageSettings{Available: true, Enabled: true, Sources: []proto.UsageSource{}}, nil
	})
	typeText(t, m, "/setting quota")
	press(t, m, key(tea.KeyEnter))
	mustShowUsage(t, m, "额度跟踪 关")
	expectUsageRequest(t, d, "usage.settings", `{}`)
	write := m.update(key(tea.KeyEnter))
	for range 2 {
		drain(t, m, event(m, proto.EventUsageSettingsChanged, struct{}{}))
	}
	drain(t, m, write)
	expectUsageRequest(t, d, "usage.setEnabled", `{"enabled":true}`)
	expectUsageRequest(t, d, "usage.settings", `{}`)
	mustShowUsage(t, m, "额度跟踪 关")
	old := event(m, proto.EventUsageSettingsChanged, struct{}{})
	press(t, m, key(tea.KeyLeft))
	current := m.update(key(tea.KeyRight))
	drain(t, m, old)
	expectUsageRequest(t, d, "usage.settings", `{}`)
	mustContain(t, m, "加载中")
	drain(t, m, event(m, proto.EventUsageSettingsChanged, struct{}{}))
	drain(t, m, current)
	for range 2 {
		expectUsageRequest(t, d, "usage.settings", `{}`)
	}
	mustShowUsage(t, m, "额度跟踪 关")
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
	t.Parallel()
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
	drain(t, m, m.popupClick(p, preview, preview.optionLeft, preview.optionY+3))
	expectUsageRequest(t, d, "usage.setSource", `{"instanceId":"pi","provider":"anthropic","item":"claude","enabled":false}`)
	rows, g := m.renderPopup(p, 100, 24)
	require.That(t, g.rows == 6 && len(p.options) == 6, g, p.options)
	for i, state := range []string{"On", "Off", "Off", "On"} {
		row := ansi.Cut(ansi.Strip(rows[g.optionY+2+i]), g.optionLeft, g.optionRight)
		require.That(t, slices.Equal(strings.Fields(strings.TrimPrefix(row, "▎")), []string{sources[i].Label, state}), row)
	}
	press(t, m, key(tea.KeyUp), key(tea.KeyUp))
	mustContain(t, m, "This TUI only", "Show on Dashboard")
	for range 3 {
		hit := m.lay.popup
		m.wheel(tea.Mouse{X: m.lay.mainX + hit.x + hit.optionLeft, Y: hit.y + hit.optionY, Button: tea.MouseWheelDown})
	}
	mustContain(t, m, "▎ pi-fable", "Quota source", "fable / pi / anthropic")
	write := m.update(key(tea.KeyEnter))
	mustContain(t, m, "Syncing")
	press(t, m, key(tea.KeyEnter), key('r'))
	drain(t, m, event(m, proto.EventUsageSettingsChanged, struct{}{}))
	noQueuedRequest(t, d)
	drain(t, m, write)
	expectUsageRequest(t, d, "usage.setSource", `{"instanceId":"pi","provider":"anthropic","item":"fable","enabled":true}`)
	expectUsageRequest(t, d, "usage.settings", `{}`)
	o, _ := p.chosen()
	require.That(t, o.label == "pi-fable" && o.detail == "On" && p.options[3].detail == "Off" && m.opts.Dashboard.Enabled("meter:quota"), p.options)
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
	require.That(t, o.data == moved && o.label == "pi · renamed" && o.detail == "Off", o)
	drain(t, m, m.popupClick(p, stale, stale.optionLeft, stale.optionY+4))
	noQueuedRequest(t, d)
}

func TestUsageSettingsSourceScrollingAndFailure(t *testing.T) {
	t.Parallel()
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
		require.That(t, g.first+g.rows == 17 && strings.Contains(last, "▎ remote-14") && strings.Contains(last, "开"), size, g, last)
		require.That(t, strings.Contains(ansi.Strip(strings.Join(rows, "\n")), "额度来源"), size, rows)
	}
	_, g := m.renderPopup(p, 32, 9)
	drain(t, m, m.popupClick(p, g, g.optionLeft, g.optionY+g.rows-1))
	expectUsageRequest(t, d, "usage.setSource", `{"instanceId":"remote","provider":"provider","item":"14","enabled":false}`)
	mustContain(t, m, "更改未确认")
	mustNotContain(t, m, "secret")
	press(t, m, key('r'))
	expectUsageRequest(t, d, "usage.settings", `{}`)
	mustShowUsage(t, m, "box", "remote-0 开")
	noQueuedRequest(t, d)
}

func TestUsageSettingsLocalPreferences(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	layout := config.DashboardLayout{{ID: "today", Hidden: true}, {ID: "meter:quota"}}.Normalized()
	welcome := "hello"
	m.opts.Dashboard, m.opts.DashboardWelcome = layout, &welcome
	require.NoError(t, m.stateStore().SaveDashboardPrefs(layout, &welcome))
	d.on(proto.MethodUsageSettings, fixedReply(proto.UsageSettings{Available: true, Sources: []proto.UsageSource{}}, nil))
	drain(t, m, m.openSettings("quota"))
	expectUsageRequest(t, d, "usage.settings", `{}`)
	press(t, m, key('r'))
	expectUsageRequest(t, d, "usage.settings", `{}`)
	mustShowUsage(t, m, "首页显示额度 显示")
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	mustContain(t, m, "仅本机 TUI", "隐藏")
	require.That(t, !layout[1].Hidden, "previous layout was mutated")
	got, title := m.stateStore().ReadPreferences().DashboardPrefs()
	require.That(t, !got.Enabled("meter:quota") && !got.Enabled("today") && got[1].ID == "meter:quota", got)
	require.That(t, title != nil && *title == welcome && slices.Equal(m.opts.Dashboard, got), got, title)
	press(t, m, key(tea.KeyEscape))
	require.That(t, m.top() == nil, "Esc did not close the quota group")
	noQueuedRequest(t, d)
}
