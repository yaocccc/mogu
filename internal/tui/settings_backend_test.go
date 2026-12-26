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
	t.Parallel()
	m, d := wideFixture(t)
	m.setInfo(proto.DaemonInfo{Hostname: "box"})
	empty := proto.BackendTools{Instances: []proto.BackendToolSettings{}}
	d.on(proto.MethodBackendTools, fixedReply(empty, nil))
	read := m.openSettings("backend-tools")
	mustContain(t, m, "加载中")
	drain(t, m, read)
	expectUsageRequest(t, d, "backend.tools", `{}`)
	mustContain(t, m, "暂无后端实例")
	v := proto.BackendTools{Instances: []proto.BackendToolSettings{{InstanceID: "custom", CustomNames: true}}}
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
	t.Parallel()
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	m.setInfo(proto.DaemonInfo{Hostname: "buildbox"})
	a := proto.BackendToolSettings{InstanceID: "one", Label: "Local", Tools: []string{"Read"}}
	b := proto.BackendToolSettings{InstanceID: "two", Label: "Remote", CustomNames: true, Tools: []string{"Read"}, DisabledTools: []string{"other:X"}}
	v := proto.BackendTools{Instances: []proto.BackendToolSettings{a, b}}
	d.on(proto.MethodBackendTools, fixedReply(v, nil))
	drain(t, m, m.openSettings("backend-tools"))
	require.That(t, m.top().settings.group == "backend-tools")
	expectUsageRequest(t, d, "backend.tools", `{}`)
	mustShowUsage(t, m, "Local (one) 0 disabled", "Remote (two) 1 disabled", "Next process start", "running sessions", "Read Not excluded")
	mustNotContain(t, m, "other:X")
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
	t.Parallel()
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	m.setInfo(proto.DaemonInfo{Hostname: "box"})
	v := proto.BackendTools{Instances: []proto.BackendToolSettings{
		{InstanceID: "one", Tools: []string{"Read"}}, {InstanceID: "two", Tools: []string{"Write"}},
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
	view(55, "Write", "one 0 disabled")
	press(t, m, key(tea.KeyEsc))
	view(55, "two 1 disabled", "Write")
	noQueuedRequest(t, d)
}

func TestBackendToolsNavigation(t *testing.T) {
	t.Parallel()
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
		{key(tea.KeyRight), "appearance"},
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
		press(t, m, tc.key)
		require.That(t, m.top().settings.group == tc.group)
		press(t, m, key(tea.KeyEsc))
		noQueuedRequest(t, d)
	}
}
