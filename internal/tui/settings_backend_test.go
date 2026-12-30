package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func TestBackendToolsRefreshAndRetry(t *testing.T) {
	m, d := wideFixture(t)
	m.setInfo(proto.DaemonInfo{Hostname: "box"})
	empty := proto.BackendTools{Instances: []proto.BackendToolSettings{}}
	d.on(proto.MethodBackendTools, fixedReply(empty, nil))
	read := m.openSettings("backend-tools")
	mustContain(t, m, "加载中")
	drain(t, m, read)
	expectUsageRequest(t, d, "backend.tools", `{}`)
	mustContain(t, m, "暂无后端实例")
	v := proto.BackendTools{Instances: []proto.BackendToolSettings{{InstanceID: "custom", BackendToolPreferences: proto.BackendToolPreferences{CustomNames: true}}}}
	d.on(proto.MethodBackendTools, fixedReply(v, nil))
	press(t, m, key('r'))
	expectUsageRequest(t, d, "backend.tools", `{}`)
	mustContain(t, m, "已禁用 0")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "按名称禁用")
	d.on(proto.MethodBackendSetToolDisabled, func(proto.Frame) (any, *proto.Error) { return nil, &proto.Error{Code: proto.CodeBusy} })
	press(t, m, key(tea.KeyEnter))
	name := strings.Repeat("a", 128)
	m.top().edit.SetValue(name)
	press(t, m, key(tea.KeyEnter))
	expectUsageRequest(t, d, "backend.setToolDisabled", `{"instanceId":"custom","tool":"`+name+`","disabled":true}`)
	mustContain(t, m, "更改未确认")
	press(t, m, key('r'))
	expectUsageRequest(t, d, "backend.tools", `{}`)
	screen(m)
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top().kind == kindInput && m.top().edit.Value() == name)
	press(t, m, key(tea.KeyEsc))
	old := event(m, proto.EventBackendToolsChanged, struct{}{})
	for range 2 {
		drain(t, m, event(m, proto.EventBackendToolsChanged, struct{}{}))
	}
	d.on(proto.MethodBackendTools, fixedReply(empty, nil))
	drain(t, m, old)
	for range 2 {
		expectUsageRequest(t, d, "backend.tools", `{}`)
	}
	mustContain(t, m, "暂无后端实例")
	noQueuedRequest(t, d)
}

func TestBackendToolsSettings(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	m.setInfo(proto.DaemonInfo{Hostname: "buildbox"})
	a := proto.BackendToolSettings{InstanceID: "one", Label: "Local", BackendToolPreferences: proto.BackendToolPreferences{Tools: []string{"Read"}}}
	b := proto.BackendToolSettings{InstanceID: "two", Label: "Remote", BackendToolPreferences: proto.BackendToolPreferences{
		CustomNames: true, Tools: []string{"Read"}, DisabledTools: []string{"other:X"},
	}}
	v := proto.BackendTools{Instances: []proto.BackendToolSettings{a, b}}
	d.on(proto.MethodBackendTools, fixedReply(v, nil))
	drain(t, m, m.openSettings("backend-tools"))
	require.That(t, m.top().settings.group == "backend-tools")
	expectUsageRequest(t, d, "backend.tools", `{}`)
	mustShowUsage(t, m, "Local (one) 0 disabled", "Remote (two) 1 disabled", "Next process start", "running sessions", "Read Not excluded")
	mustNotContain(t, m, "other:X")
	frameHeight := m.lay.popup.h
	press(t, m, key(tea.KeyEnter))
	mustShowUsage(t, m, "Local (one)", "▎ Read Not excluded", "back")
	mustShowUsage(t, m, "Remote (two) 1 disabled")
	mustNotContain(t, m, "Disable by name")
	noQueuedRequest(t, d)
	a.DisabledTools = []string{"Read"}
	v.Instances = []proto.BackendToolSettings{b, a}
	d.on(proto.MethodBackendSetToolDisabled, fixedReply(v, nil))
	press(t, m, key(tea.KeyEnter))
	expectUsageRequest(t, d, "backend.setToolDisabled", `{"instanceId":"one","tool":"Read","disabled":true}`)
	mustShowUsage(t, m, "Local (one)", "▎ Read Disabled")
	a.DisabledTools = nil
	v.Instances[1] = a
	d.on(proto.MethodBackendSetToolDisabled, fixedReply(v, nil))
	press(t, m, key(tea.KeyEnter))
	expectUsageRequest(t, d, "backend.setToolDisabled", `{"instanceId":"one","tool":"Read","disabled":false}`)
	press(t, m, key(tea.KeyLeft))
	mustShowUsage(t, m, "▎ Local (one) 0 disabled")
	g := m.lay.popup
	drain(t, m, m.popupClick(m.top(), g, g.x+g.optionLeft, g.y+g.optionY))
	mustShowUsage(t, m, "Remote (two)", "other:X Disabled")
	require.That(t, m.lay.popup.h == frameHeight, "custom names changed frame height", frameHeight, m.lay.popup.h)
	press(t, m, key(tea.KeyEsc))
	mustShowUsage(t, m, "▎ Remote (two) 1 disabled")
	press(t, m, key(tea.KeyEnter), key(tea.KeyUp), key(tea.KeyEnter))
	p := m.top()
	require.That(t, p.kind == kindInput)
	for _, bad := range []string{" A", "a ", ".x", "é", strings.Repeat("a", 129)} {
		p.edit.SetValue(bad)
		press(t, m, key(tea.KeyEnter))
		require.That(t, m.top() == p, bad)
		noQueuedRequest(t, d)
	}
	p.edit.SetValue("_A.b-1:C")
	b.DisabledTools = []string{"_A.b-1:C", "other:X"}
	v.Instances[0] = b
	d.on(proto.MethodBackendSetToolDisabled, fixedReply(v, nil))
	press(t, m, key(tea.KeyEnter))
	expectUsageRequest(t, d, "backend.setToolDisabled", `{"instanceId":"two","tool":"_A.b-1:C","disabled":true}`)
	mustShowUsage(t, m, "_A.b-1:C Disabled")
	b.DisabledTools = []string{"_A.b-1:C"}
	v.Instances[0] = b
	d.on(proto.MethodBackendSetToolDisabled, fixedReply(v, nil))
	press(t, m, key(tea.KeyUp), key(tea.KeyEnter))
	expectUsageRequest(t, d, "backend.setToolDisabled", `{"instanceId":"two","tool":"other:X","disabled":false}`)
	mustNotContain(t, m, "other:X")
	mustShowUsage(t, m, "Remote (two)", "▎ Disable by name")

	// A refresh while editing must not redirect a write to the remaining instance.
	press(t, m, key(tea.KeyEnter))
	m.top().edit.SetValue("stale")
	v.Instances = []proto.BackendToolSettings{a}
	d.on(proto.MethodBackendTools, fixedReply(v, nil))
	drain(t, m, event(m, proto.EventBackendToolsChanged, struct{}{}))
	expectUsageRequest(t, d, "backend.tools", "{}")
	press(t, m, key(tea.KeyEnter), key(tea.KeyEnter))
	mustShowUsage(t, m, "Remote (two) · Selection removed", "Local (one) 0 disabled")
	noQueuedRequest(t, d)
}

func TestBackendToolsSplit(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	m.setInfo(proto.DaemonInfo{Hostname: "box"})
	v := proto.BackendTools{Instances: []proto.BackendToolSettings{
		{InstanceID: "one", BackendToolPreferences: proto.BackendToolPreferences{Tools: []string{"Read"}}},
		{InstanceID: "two", BackendToolPreferences: proto.BackendToolPreferences{Tools: []string{"Write"}}},
	}}
	d.on(proto.MethodBackendTools, fixedReply(v, nil))
	drain(t, m, m.openSettings("backend-tools"))
	expectUsageRequest(t, d, "backend.tools", `{}`)
	p := m.top()
	view := func(w int, want, absent string) popupGeom {
		rows, g := m.renderSettings(p, w, 20)
		s := strings.Join(strings.Fields(ansi.Strip(strings.Join(rows, "\n"))), " ")
		require.That(t, strings.Contains(s, want) && !strings.Contains(s, absent), s)
		return g
	}
	click := func(g popupGeom, x int) { drain(t, m, m.popupClick(p, g, x, g.optionY)) }
	first := view(100, "Read", "Write")
	press(t, m, key(tea.KeyDown))
	click(first, first.previewLeft)
	second := view(100, "Write", "Read")
	press(t, m, key('r'))
	expectUsageRequest(t, d, "backend.tools", `{}`)
	click(second, second.previewLeft)
	click(second, second.optionLeft)
	noQueuedRequest(t, d)
	m.setInfo(proto.DaemonInfo{Hostname: strings.Repeat("x", 120)})
	g := view(100, "Write", "Read")
	click(g, g.previewLeft)
	noQueuedRequest(t, d)
	m.setInfo(proto.DaemonInfo{Hostname: "box"})
	g = view(100, "Write", "Read")
	v.Instances[1].DisabledTools = []string{"Write"}
	d.on(proto.MethodBackendSetToolDisabled, fixedReply(v, nil))
	click(g, g.previewLeft)
	expectUsageRequest(t, d, "backend.setToolDisabled", `{"instanceId":"two","tool":"Write","disabled":true}`)
	view(100, "▎ two 1 disabled", "▎ Write")
	press(t, m, key(tea.KeyEnter))
	detail := view(100, "› two 1 disabled", "▎ two")
	view(80, "▎ Write Disabled", "Read")
	view(80, "Next process start only", "only…")
	require.That(t, detail.optionLeft == g.previewLeft)
	press(t, m, key('r'))
	expectUsageRequest(t, d, "backend.tools", `{}`)
	click(detail, g.optionLeft)
	detail = view(100, "› two 1 disabled", "▎ two")
	click(detail, g.optionLeft)
	one := view(100, "› one 0 disabled", "▎ one")
	click(one, g.optionLeft)
	view(100, "▎ one 0 disabled", "› one")
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	view(55, "Write", "one 0 disabled")
	press(t, m, key(tea.KeyEsc))
	view(55, "two 1 disabled", "Write")
	noQueuedRequest(t, d)
}

func TestBackendToolsPendingHook(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	m.setInfo(proto.DaemonInfo{Hostname: "box"})
	v := proto.BackendTools{Instances: []proto.BackendToolSettings{{
		InstanceID: "work", Pending: &proto.BackendToolPreferences{
			CustomNames: true, Tools: []string{"Read", "Write", "Edit", "Run", "Task", "Search", "Ask"},
			DisabledTools: []string{"Read", "plugin.Run"},
		},
	}}}
	d.on(proto.MethodBackendTools, fixedReply(v, nil))
	drain(t, m, m.openSettings("backend-tools"))
	expectUsageRequest(t, d, "backend.tools", "{}")
	mustShowUsage(t, m, "work Hook required", "Read Pending", "plugin.Run Pending", "Disable by name", "Pending · Hook required")
	mustNotContain(t, m, "Next process start")
	press(t, m, key(tea.KeyEnter), key(tea.KeyUp), key(tea.KeyUp))
	rows, _ := m.renderSettings(m.top(), 55, 20)
	narrow := ansi.Strip(strings.Join(rows, "\n"))
	require.That(t, strings.Contains(narrow, "Pending · Hook required"), narrow)
	v.Instances[0].Pending.DisabledTools = []string{"Read"}
	d.on(proto.MethodBackendSetToolDisabled, fixedReply(v, nil))
	press(t, m, key(tea.KeyEnter))
	expectUsageRequest(t, d, "backend.setToolDisabled", `{"instanceId":"work","tool":"plugin.Run","disabled":false}`)
	mustNotContain(t, m, "plugin.Run")
}

func TestBackendToolHookConfirmation(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	m.setInfo(proto.DaemonInfo{Hostname: "box"})
	const path = "/home/work/config/hooks.json"
	prefs := proto.BackendToolPreferences{Tools: []string{"Run"}, CustomNames: true, DisabledTools: []string{"Run"}}
	inst := proto.BackendToolSettings{InstanceID: "work", Pending: &prefs, Hook: &proto.BackendToolHook{Path: path}}
	v := proto.BackendTools{Instances: []proto.BackendToolSettings{inst}}
	d.on(proto.MethodBackendTools, fixedReply(v, nil))
	drain(t, m, m.openSettings("backend-tools"))
	expectUsageRequest(t, d, "backend.tools", "{}")
	mustShowUsage(t, m, "Run Pending", "Install Hook")
	g := m.lay.popup
	drain(t, m, m.popupClick(m.top(), g, g.x+g.previewLeft, g.y+g.optionY+2))
	mustShowUsage(t, m, "Install Hook", "box", "work", path, "Back up", "Cancel")
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	mustShowUsage(t, m, "▎ Install Hook", path)
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, path)
	drain(t, m, event(m, proto.EventBackendToolsChanged, struct{}{}))
	expectUsageRequest(t, d, "backend.tools", "{}")
	press(t, m, key('y'))
	noQueuedRequest(t, d)
	require.That(t, strings.Contains(m.toast.text, "Review the Hook again"), m.toast)
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, path)
	v.Instances[0].BackendToolPreferences, v.Instances[0].Pending = prefs, nil
	v.Instances[0].Hook = &proto.BackendToolHook{Path: path, Installed: true}
	d.on(proto.MethodBackendSetToolHook, fixedReply(v, nil))
	press(t, m, key(tea.KeyRight), key(tea.KeyEnter))
	expectUsageRequest(t, d, "backend.setToolHook", `{"instanceId":"work","action":"install","confirmPath":"/home/work/config/hooks.json"}`)
	mustShowUsage(t, m, "Run Disabled", "Uninstall Hook", "Installed")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "Uninstall Hook")
	d.on(proto.MethodBackendSetToolHook, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable}))
	press(t, m, key('y'))
	expectUsageRequest(t, d, "backend.setToolHook", `{"instanceId":"work","action":"uninstall","confirmPath":"/home/work/config/hooks.json"}`)
	expectUsageRequest(t, d, "backend.tools", "{}")
	mustContain(t, m, "Hook change unconfirmed", "Uninstall Hook")
	noQueuedRequest(t, d)
}

func TestBackendToolHookUnconfirmed(t *testing.T) {
	for _, scenario := range []string{"invalidation", "switch"} {
		t.Run(scenario, func(t *testing.T) {
			m, d := wideFixture(t)
			m.setLanguage(i18n.English)
			m.setInfo(proto.DaemonInfo{Hostname: "box"})
			inst := proto.BackendToolSettings{InstanceID: "work", Pending: &proto.BackendToolPreferences{CustomNames: true},
				Hook: &proto.BackendToolHook{Path: "/srv/config/hooks.json"}}
			d.on(proto.MethodBackendTools, fixedReply(proto.BackendTools{Instances: []proto.BackendToolSettings{inst}}, nil))
			d.on(proto.MethodBackendSetToolHook, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable}))
			drain(t, m, m.openSettings("backend-tools"))
			expectUsageRequest(t, d, "backend.tools", "{}")
			mustShowUsage(t, m, "Install Hook")
			press(t, m, key(tea.KeyEnter), key(tea.KeyUp), key(tea.KeyEnter))
			mustContain(t, m, inst.Hook.Path)
			write := m.popupKey(m.top(), key('y'))
			if scenario == "invalidation" {
				// A rename can succeed before directory sync reports failure.
				inst.BackendToolPreferences, inst.Pending = *inst.Pending, nil
				inst.Hook.Installed = true
				d.on(proto.MethodBackendTools, fixedReply(proto.BackendTools{Instances: []proto.BackendToolSettings{inst}}, nil))
				drain(t, m, event(m, proto.EventBackendToolsChanged, struct{}{}))
			} else {
				drain(t, m, m.switchSettings(m.top(), "appearance"))
			}
			drain(t, m, write)
			expectUsageRequest(t, d, "backend.setToolHook", `{"instanceId":"work","action":"install","confirmPath":"/srv/config/hooks.json"}`)
			if scenario == "switch" {
				require.That(t, m.top().settings.group == "appearance")
			} else {
				expectUsageRequest(t, d, "backend.tools", "{}")
				mustContain(t, m, "Uninstall Hook")
			}
			noQueuedRequest(t, d)
			require.That(t, m.toast.level == levelWarning && strings.Contains(m.toast.text, "Hook change unconfirmed"), m.toast)
		})
	}
}

func TestBackendToolHookShortScreen(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.Chinese)
	m.setInfo(proto.DaemonInfo{Hostname: "box"})
	path := "/srv/a  b/" + strings.Repeat("long/", 12) + "hooks.json"
	inst := proto.BackendToolSettings{InstanceID: "work", Pending: &proto.BackendToolPreferences{CustomNames: true}, Hook: &proto.BackendToolHook{Path: path}}
	d.on(proto.MethodBackendTools, fixedReply(proto.BackendTools{Instances: []proto.BackendToolSettings{inst}}, nil))
	drain(t, m, m.openSettings("backend-tools"))
	expectUsageRequest(t, d, "backend.tools", "{}")
	mustShowUsage(t, m, "box", "安装 Hook")
	press(t, m, key(tea.KeyEnter), key(tea.KeyUp), key(tea.KeyEnter))
	p := m.top()
	require.That(t, p.tag == "tool-hook" && strings.Contains(p.message, path), p.message)
	rows, _ := m.renderPopup(p, 42, 9)
	visible := ansi.Strip(strings.Join(rows, "\n"))
	require.That(t, !p.messageEnd && p.options[1].disabled && strings.Contains(visible, "取消"), rows)
	require.That(t, strings.Contains(visible, "/srv/a  b/"), visible)
	rows, _ = m.renderPopup(p, 30, 9)
	visible = ansi.Strip(strings.Join(rows, "\n"))
	require.That(t, strings.Contains(visible, "Shift+↑↓"), visible)
	press(t, m, key('y'))
	noQueuedRequest(t, d)
	m.wheel(tea.Mouse{Button: tea.MouseWheelDown})
	require.That(t, p.messageTop > 0 && p.options[p.selected].value == "no", p.messageTop, p.selected)
	for range 40 {
		if p.messageEnd {
			break
		}
		press(t, m, key(tea.KeyDown, tea.ModShift))
		m.renderPopup(p, 42, 9)
	}
	require.That(t, p.messageEnd && !p.options[1].disabled && p.options[p.selected].value == "no")
	m.generation++
	press(t, m, key('y'))
	noQueuedRequest(t, d)
}

func TestBackendToolHookDetails(t *testing.T) {
	m, d := wideFixture(t)
	m.setInfo(proto.DaemonInfo{Hostname: "box"})
	h := &proto.BackendToolHook{Path: "/srv/a  b/" + strings.Repeat("long/", 9) + "hooks.json", Problem: "conflict"}
	drain(t, m, m.reviewToolHook(nil, &daemonSettingsPage{target: m.settingsHost()}, backendToolRow{identity: "work", hook: h}))
	p := m.top()
	require.That(t, p.kind == kindText && len(p.options) == 0)
	rows, _ := m.renderPopup(p, 42, 9)
	visible := ansi.Strip(strings.Join(rows, "\n"))
	require.That(t, strings.Contains(visible, "/srv/a  b/"), visible)
	noQueuedRequest(t, d)
}

func TestBackendToolsNavigation(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	m.setInfo(proto.DaemonInfo{Hostname: "box"})
	v := proto.BackendTools{Instances: []proto.BackendToolSettings{
		{InstanceID: "a", Label: "Same"}, {InstanceID: "b", Label: "Same"},
	}}
	d.on(proto.MethodBackendTools, fixedReply(v, nil))
	for _, tc := range []struct {
		key   tea.KeyPressMsg
		group string
	}{
		{key(tea.KeyTab), "appearance"},
		{key(tea.KeyTab, tea.ModShift), "connection"},
	} {
		drain(t, m, m.openSettings("backend-tools"))
		expectUsageRequest(t, d, "backend.tools", "{}")
		press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
		mustShowUsage(t, m, "Same (b)", "Cannot disable tools")
		mustNotContain(t, m, "Next process start")
		press(t, m, key(tea.KeyEnter))
		mustShowUsage(t, m, "Cannot disable tools")
		g := m.lay.popup
		drain(t, m, m.popupClick(m.top(), g, g.x-1, g.y))
		mustShowUsage(t, m, "▎ Same (b) Read-only")
		m.setLanguage(i18n.Chinese)
		press(t, m, key(tea.KeyEnter))
		rows, _ := m.renderSettings(m.top(), 55, 20)
		narrow := ansi.Strip(strings.Join(rows, "\n"))
		require.That(t, strings.Contains(narrow, "只读") && strings.Contains(narrow, "无法禁用工具"), narrow)
		m.setLanguage(i18n.English)
		press(t, m, key(tea.KeyRight))
		require.That(t, m.top().settings.group == "backend-tools" && settingDetail(m.top()))
		press(t, m, tc.key)
		require.That(t, m.top().settings.group == tc.group)
		press(t, m, key(tea.KeyEsc))
		noQueuedRequest(t, d)
	}
}
