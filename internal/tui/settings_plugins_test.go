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

func expectPluginState(t *testing.T, d *fakeDaemon, id string, enabled bool) {
	t.Helper()
	var v proto.PluginSetEnabledParams
	expect(t, d, proto.MethodPluginsSetEnabled, &v)
	require.That(t, v.ID == id && v.Enabled == enabled, v)
}

// Enter opens a plugin without writing. Left returns to the catalog but never changes groups.
func TestSettingPluginArrowLevels(t *testing.T) {
	m, d := wideFixture(t)
	m.setInfo(proto.DaemonInfo{})
	catalog := proto.PluginList{Plugins: []proto.PluginInfo{{ID: "example", Available: true}}}
	d.on(proto.MethodPluginsList, func(proto.Frame) (any, *proto.Error) { return catalog, nil })
	d.on(proto.MethodUsageSettings, fixedReply(proto.UsageSettings{Available: true, Sources: []proto.UsageSource{}}, nil))
	p := openSetting(t, m)
	d.on(proto.MethodBackendTools, fixedReply(proto.BackendTools{Instances: []proto.BackendToolSettings{}}, nil))
	press(t, m, key(tea.KeyTab, tea.ModShift))
	expectUsageRequest(t, d, "backend.tools", `{}`)
	d.on(proto.MethodDelegatesList, fixedReply(proto.DelegateList{Profiles: []proto.DelegateProfile{}}, nil))
	press(t, m, key(tea.KeyTab, tea.ModShift), key(tea.KeyTab, tea.ModShift), key(tea.KeyTab, tea.ModShift))
	expectUsageRequest(t, d, proto.MethodDelegatesList, `{}`)
	expect(t, d, proto.MethodPluginsList, nil)
	page, ok := p.stash.(*daemonSettingsPage)
	require.That(t, ok && page.list == nil && p.options[0].value == "lua/example", "Shift+Tab did not open the catalog")
	press(t, m, key(tea.KeyEnter))
	require.That(t, page.list != nil && p.options[0].value == "enabled", "Enter did not open the plugin")
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyLeft))
	require.That(t, page.list == nil && p.stash == page && p.options[0].value == "lua/example", "left did not return to the catalog")
	press(t, m, key(tea.KeyLeft))
	require.That(t, m.top() == p && p.settings.group == "plugins" && page.list == nil)
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyTab, tea.ModShift))
	expectUsageRequest(t, d, "usage.settings", `{}`)
	require.That(t, m.top() == p && p.settings.group == "quota")

	// Tab leaves an open plugin without toggling it.
	press(t, m, key(tea.KeyTab))
	expect(t, d, proto.MethodPluginsList, nil)
	page = p.stash.(*daemonSettingsPage)
	press(t, m, key(tea.KeyEnter))
	require.That(t, page.list != nil, "Enter did not open the plugin")
	press(t, m, key(tea.KeyRight))
	require.That(t, m.top() == p && p.settings.group == "plugins" && page.list != nil)
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyTab))
	require.That(t, p.settings.group == "delegates")
	expectUsageRequest(t, d, proto.MethodDelegatesList, `{}`)
	press(t, m, key(tea.KeyTab))
	require.That(t, m.top() == p && p.settings.group == "connection")
	noQueuedRequest(t, d)
}

func TestSettingPluginCatalogAndDirectToggle(t *testing.T) {
	m, d := wideFixture(t)
	m.setInfo(proto.DaemonInfo{})
	plugin := proto.PluginInfo{ID: "example", Name: "\x1b[31mSample\x1b[0m", Description: "静态\n简介\a", Available: true}
	catalog := proto.PluginList{Plugins: []proto.PluginInfo{plugin, {ID: "broken", Enabled: true}}}
	d.on(proto.MethodPluginsList, func(proto.Frame) (any, *proto.Error) { return catalog, nil })
	d.on(proto.MethodPluginsSetEnabled, func(f proto.Frame) (any, *proto.Error) {
		v, _ := decode[proto.PluginSetEnabledParams](f.Params)
		list := slices.Clone(catalog.Plugins)
		for i := range list {
			if list[i].ID == v.ID {
				list[i].Enabled, list[i].Active = v.Enabled, v.Enabled
			}
		}
		return proto.PluginList{Plugins: list}, nil
	})
	p := openSetting(t, m)
	drain(t, m, event(m, proto.EventPluginsChanged, struct{}{}))
	noQueuedRequest(t, d)
	drain(t, m, m.switchSettings(p, "plugins"))
	expect(t, d, proto.MethodPluginsList, nil)
	require.That(t, p.options[0].label == "Sample · example" && p.options[0].hint == "静态 简介", p.options[0])
	box, g := m.renderPopup(p, 70, 16)
	text := ansi.Strip(strings.Join(box, "\n"))
	for _, s := range []string{"example", "静态 简介", "[✓] broken", "[ ] 启用插件"} {
		require.That(t, strings.Contains(text, s), s, text)
	}
	require.That(t, len(p.options) == 2 && g.rows == 2 && !strings.Contains(text, "暂无描述"), text)
	screen(m)
	hit := m.lay.popup
	wheel := tea.Mouse{X: m.lay.mainX + hit.x + hit.optionRight + 3, Y: hit.y + hit.optionY, Button: tea.MouseWheelDown}
	m.wheel(wheel) // scrolling only targets the focused column
	require.That(t, p.selected == 0)
	wheel.X = m.lay.mainX + hit.x + hit.optionLeft
	m.wheel(wheel)
	require.That(t, p.selected == 1)
	mustContain(t, m, "broken", "暂无描述", "[✓] 启用插件", "缺源")
	mustNotContain(t, m, "静态 简介")
	// A click on the preview switch writes immediately, even with the
	// catalog focused. A missing source can be disabled but not enabled.
	hit = m.lay.popup
	toggle := tea.Mouse{X: m.lay.mainX + hit.x + hit.optionRight + 3, Y: hit.y + hit.optionY, Button: tea.MouseLeft}
	write := m.click(toggle)
	drain(t, m, m.click(toggle))
	noQueuedRequest(t, d)
	drain(t, m, write)
	expectPluginState(t, d, "broken", false)
	mustContain(t, m, "[ ] 启用插件", "缺源", "打开")
	drain(t, m, m.click(toggle))
	noQueuedRequest(t, d)

	// Clicking a different plugin opens its editor, not the switch.
	drain(t, m, m.popupClick(p, g, g.optionLeft, g.optionY))
	press(t, m, key('y'))
	mustContain(t, m, "example", "静态 简介", "[ ] 启用插件", "所有客户端", "暂无其他配置", "broken", "Sample")
	mustNotContain(t, m, "y 确认", "缺源")
	noQueuedRequest(t, d)
	_, detail := m.renderPopup(p, 70, 16)
	require.That(t, detail.h == g.h && detail.w == g.w && detail.optionLeft == g.optionRight+3, detail, g)
	drain(t, m, m.popupClick(p, detail, detail.optionLeft, detail.optionY+detail.rows+1))
	noQueuedRequest(t, d)
	// Before the ack, repeated clicks and keys are not queued for another write.
	cmd := m.popupClick(p, detail, detail.optionLeft, detail.optionY)
	drain(t, m, m.popupClick(p, detail, detail.optionLeft, detail.optionY))
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	// The daemon broadcasts plugins.changed before the write's reply. The
	// reply already carries the new list: no extra read, no second write.
	drain(t, m, event(m, proto.EventPluginsChanged, struct{}{}))
	drain(t, m, cmd)
	expectPluginState(t, d, plugin.ID, true)
	mustContain(t, m, "[✓] 启用插件")
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyEnter))
	expectPluginState(t, d, plugin.ID, false)
	mustContain(t, m, "[ ] 启用插件")
	refresh := event(m, proto.EventPluginsChanged, struct{}{})
	press(t, m, key(tea.KeyEnter))
	drain(t, m, m.popupClick(p, detail, detail.optionLeft, detail.optionY))
	noQueuedRequest(t, d)
	drain(t, m, refresh)
	expect(t, d, proto.MethodPluginsList, nil)
	press(t, m, key(tea.KeyEscape), key(tea.KeyEscape))
	drain(t, m, event(m, proto.EventPluginsChanged, struct{}{}))
	noQueuedRequest(t, d)
}

func TestSettingPluginColumns(t *testing.T) {
	for _, lang := range []i18n.Language{i18n.Chinese, i18n.English} {
		m, d := wideFixture(t)
		m.setLanguage(lang)
		m.setInfo(proto.DaemonInfo{PluginWidgets: []proto.PluginWidget{
			{Kind: "sidebar", ID: "todo.tasks", Title: "Todo"},
			{Kind: "sidebar", ID: "deploy.jobs", Title: "Deploy"},
		}})
		d.on(proto.MethodPluginsList, func(proto.Frame) (any, *proto.Error) {
			return proto.PluginList{Plugins: []proto.PluginInfo{
				{ID: "todo", Name: "Todo", Description: "Todo notes", Enabled: true, Active: true, Available: true},
				{ID: "deploy", Name: "Deploy", Description: "Deploy jobs", Active: true, Available: true},
			}}, nil
		})
		p := openSetting(t, m)
		for _, size := range [][2]int{{70, 16}, {100, 24}} {
			render := func() ([]string, popupGeom) {
				t.Helper()
				box, g := m.renderPopup(p, size[0], size[1])
				for i := range box {
					box[i] = ansi.Strip(box[i])
					require.That(t, ansi.StringWidth(box[i]) == g.w, lang, size, box[i])
				}
				return box, g
			}
			_, nav := render()
			drain(t, m, m.switchSettings(p, "plugins"))
			expect(t, d, proto.MethodPluginsList, nil)
			before, list := render()
			require.That(t, nav.w == list.w && nav.h == list.h, lang, size, nav, list)
			require.That(t, list.optionLeft == 3 && list.optionLeft == nav.optionLeft, "content moved", lang, nav, list)
			require.That(t, slices.Equal(list.settingTabs, nav.settingTabs), "group tabs moved", lang, nav, list)
			require.That(t, strings.Contains(before[1], m.tr("Plugins", "插件")), "tabs missing", before[1])
			x := list.optionRight + 3
			column := func(rows []string, start, end int) string {
				var lines []string
				for _, s := range rows[1 : len(rows)-3] {
					lines = append(lines, ansi.Cut(s, start, end))
				}
				return strings.Join(lines, "\n")
			}
			middle := column(before, list.optionLeft, list.optionRight)
			for _, label := range []string{"[✓] Todo", "[ ] Deploy"} {
				require.That(t, strings.Contains(middle, label), lang, size, middle)
			}
			require.That(t, !strings.Contains(middle, "notes") && !strings.Contains(middle, "jobs"), lang, size, middle)
			preview := column(before, x, list.w)
			require.That(t, strings.Contains(preview, "Todo notes") && !strings.Contains(preview, "▎") && strings.Contains(preview, m.tr("[✓] Sidebar", "[✓] 侧栏")), lang, size, preview)
			// Neither the divider nor the description is part of the switch.
			drain(t, m, m.popupClick(p, list, x-1, list.optionY))
			drain(t, m, m.popupClick(p, list, x, list.optionY+len(list.pluginRows)+1))
			press(t, m, key(tea.KeyDown))
			// A click using a stale preview cannot target a different plugin.
			drain(t, m, m.popupClick(p, list, x, list.optionY))
			noQueuedRequest(t, d)
			after, moved := render()
			preview = column(after, x, list.w)
			require.That(t, moved.optionRight == list.optionRight && strings.Contains(preview, "Deploy jobs") && strings.Contains(preview, m.tr("Sidebar", "侧栏")) && !strings.Contains(preview, "Todo notes"), lang, size, preview)
			press(t, m, key(tea.KeyEnter))
			editing, detail := render()
			require.That(t, detail.w == list.w && detail.h == list.h && detail.optionLeft == x && detail.rows == 2, lang, size, list, detail)
			// Only the cursor moves to the detail column; the list stays in place.
			unmarked := strings.ReplaceAll(ansi.Strip(column(after, 0, x)), "▎", " ")
			require.That(t, ansi.Strip(column(editing, 0, x)) == unmarked && strings.Contains(column(editing, x, list.w), "▎"), lang, size, editing)
			// The left column stays live. Another entry opens its detail directly;
			// the current entry takes focus back to the catalog.
			drain(t, m, m.popupClick(p, detail, list.optionLeft, list.optionY))
			switched, detail := render()
			require.That(t, detail.optionLeft == x && strings.Contains(column(switched, x, list.w), "Todo notes"), lang, size, switched)
			drain(t, m, m.popupClick(p, detail, list.optionLeft, list.optionY+1))
			_, detail = render()
			drain(t, m, m.popupClick(p, detail, list.optionLeft, list.optionY+1))
			require.That(t, !settingDetail(p) && p.selected == 1)
			back, _ := render()
			require.That(t, slices.Equal(after, back), lang, size, back)
			drain(t, m, m.switchSettings(p, "appearance"))
			noQueuedRequest(t, d)
		}
	}
}

func TestSettingPluginFailureAndLateReplies(t *testing.T) {
	m, d := wideFixture(t)
	m.setInfo(proto.DaemonInfo{})
	m.setLanguage(i18n.English)
	d.on(proto.MethodPluginsList, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeBusy, Message: "secret"}
	})
	drain(t, m, m.openSettings("plugins"))
	expect(t, d, proto.MethodPluginsList, nil)
	mustContain(t, m, "List failed")
	mustNotContain(t, m, "secret")
	v := proto.PluginList{Plugins: []proto.PluginInfo{{ID: "first", Available: true}}}
	d.on(proto.MethodPluginsList, func(proto.Frame) (any, *proto.Error) { return v, nil })
	d.on(proto.MethodPluginsSetEnabled, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeBackend, Message: "secret"}
	})
	press(t, m, key('r'), key(tea.KeyEnter), key(tea.KeyEnter))
	expect(t, d, proto.MethodPluginsList, nil)
	expectPluginState(t, d, "first", true)
	mustContain(t, m, "Change unconfirmed")
	mustNotContain(t, m, "secret")
	noQueuedRequest(t, d)
	// Leave and reopen the very same popup while the first read is pending.
	old := m.update(key('r'))
	press(t, m, key(tea.KeyTab))
	expectUsageRequest(t, d, proto.MethodDelegatesList, `{}`)
	current := m.update(key(tea.KeyTab, tea.ModShift))
	drain(t, m, old)
	expect(t, d, proto.MethodPluginsList, nil)
	mustContain(t, m, "Loading")
	// Coalesce notifications while reading, and refetch once on completion.
	drain(t, m, event(m, proto.EventPluginsChanged, struct{}{}))
	drain(t, m, event(m, proto.EventPluginsChanged, struct{}{}))
	drain(t, m, current)
	expect(t, d, proto.MethodPluginsList, nil)
	expect(t, d, proto.MethodPluginsList, nil)
	mustContain(t, m, "first", "No description")
	press(t, m, key(tea.KeyEnter))
	gen := m.generation
	m.dropConnection()
	drain(t, m, m.openSettings("plugins"))
	drain(t, m, m.update(wireMsg{gen: gen, Message: client.Message{Frame: proto.Frame{Event: proto.EventPluginsChanged}}}))
	press(t, m, key('y'))
	mustContain(t, m, "Disconnected")
	mustNotContain(t, m, "first", "Todos position")
	noQueuedRequest(t, d)
}

func TestSettingPluginEmptyAndScrolling(t *testing.T) {
	m, d := wideFixture(t)
	m.setInfo(proto.DaemonInfo{})
	d.on(proto.MethodPluginsList, func(proto.Frame) (any, *proto.Error) { return proto.PluginList{}, nil })
	drain(t, m, m.openSettings("plugins"))
	expect(t, d, proto.MethodPluginsList, nil)
	mustContain(t, m, "未发现插件", "plugins/")
	mustNotContain(t, m, "Todos 显示位置", "quota")
	require.That(t, len(m.top().options) == 1, m.top().options)
	var list proto.PluginList
	for i := range 12 {
		list.Plugins = append(list.Plugins, proto.PluginInfo{ID: "plugin" + itoa(i), Available: true})
	}
	d.on(proto.MethodPluginsList, func(proto.Frame) (any, *proto.Error) { return list, nil })
	press(t, m, key('r'))
	expect(t, d, proto.MethodPluginsList, nil)
	p := m.top()
	for _, size := range [][2]int{{100, 24}, {70, 16}, {60, 12}, {44, 15}, {32, 9}} {
		p.moveTo(m, 11)
		rows, g := m.renderPopup(p, size[0], size[1])
		last := g.optionY + g.rows - 1
		require.That(t, g.first+g.rows == 12 && strings.Contains(ansi.Strip(rows[last]), "plugin11"), size, g)
		require.That(t, strings.Contains(strings.Join(rows, "\n"), "暂无描述") == (size[0] >= 60), size, g)
		drain(t, m, m.popupClick(p, g, g.optionLeft, g.optionY))
		detail := p.stash.(*daemonSettingsPage)
		require.That(t, detail.list != nil && p.title == list.Plugins[g.first].ID, size, g)
		rows, editor := m.renderPopup(p, size[0], size[1])
		require.That(t, strings.Contains(strings.Join(rows, "\n"), "暂无描述"), size, g)
		if size[0] >= 60 {
			require.That(t, editor.optionLeft > g.optionRight && strings.Contains(ansi.Strip(rows[last]), "plugin11"), size, editor)
		} else {
			require.That(t, editor.optionLeft == g.optionLeft && !strings.Contains(ansi.Strip(strings.Join(rows, "\n")), "plugin11"), size, editor)
		}
		press(t, m, key(tea.KeyEscape))
		_, back := m.renderPopup(p, size[0], size[1])
		require.That(t, p.selected == g.first && back.first == g.first && detail.list == nil, size, g, back)
	}
	noQueuedRequest(t, d)
}

func TestSettingPluginDetailsFollowID(t *testing.T) {
	m, d := wideFixture(t)
	m.setInfo(proto.DaemonInfo{PluginWidgets: []proto.PluginWidget{
		{Kind: "sidebar", ID: "deploy.jobs", Title: "Deploy"},
		{Kind: "sidebar", ID: "build.jobs", Title: "Build"},
	}})
	deploy := proto.PluginInfo{ID: "deploy", Name: "Deploy", Available: true, Active: true}
	build := proto.PluginInfo{ID: "build", Name: "Build", Available: true, Active: true, Enabled: true}
	catalog := proto.PluginList{Plugins: []proto.PluginInfo{deploy}}
	d.on(proto.MethodPluginsList, func(proto.Frame) (any, *proto.Error) { return catalog, nil })
	drain(t, m, m.openSettings("plugins"))
	expect(t, d, proto.MethodPluginsList, nil)
	press(t, m, key(tea.KeyEnter), key(tea.KeyDown), key(tea.KeyEnter))
	mustContain(t, m, "deploy", "[ ] 启用插件", "仅本机 TUI", "[ ] 侧栏")
	mustNotContain(t, m, "Todos 显示位置")
	require.That(t, slices.Equal(m.opts.HiddenPluginSidebar, []string{"deploy.jobs"}))
	noQueuedRequest(t, d)

	// An insertion before the current plugin must not change the editor target.
	catalog.Plugins = []proto.PluginInfo{build, deploy}
	drain(t, m, event(m, proto.EventPluginsChanged, struct{}{}))
	expect(t, d, proto.MethodPluginsList, nil)
	mustContain(t, m, "deploy", "仅本机 TUI", "[ ] 侧栏")
	mustContain(t, m, "Build") // still visible in the middle column
	press(t, m, key(tea.KeyEscape))
	o, _ := m.top().chosen()
	require.That(t, o.value == "lua/deploy", o)
	press(t, m, key(tea.KeyUp), key(tea.KeyEnter), key(tea.KeyDown), key(tea.KeyEnter))
	mustContain(t, m, "build", "[ ] 侧栏")
	require.That(t, slices.Equal(m.opts.HiddenPluginSidebar, []string{"deploy.jobs", "build.jobs"}))
	press(t, m, key(tea.KeyUp))
	mustContain(t, m, "停用", "所有客户端")
	catalog.Plugins = []proto.PluginInfo{deploy}
	refresh := event(m, proto.EventPluginsChanged, struct{}{})
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	drain(t, m, refresh)
	expect(t, d, proto.MethodPluginsList, nil)
	mustContain(t, m, "Deploy", "打开")
	mustContain(t, m, "[ ] 启用插件") // the remaining plugin's preview
	mustNotContain(t, m, "build", "停用插件", "y 确认")
	noQueuedRequest(t, d)
}

func TestSettingPluginReload(t *testing.T) {
	m, d := wideFixture(t)
	m.setInfo(proto.DaemonInfo{Hostname: "buildbox"})
	info := proto.PluginInfo{ID: "demo", Name: "Demo", Active: true, Enabled: true, Available: true, Version: "2.0", ActiveVersion: "1.0", SourceChanged: true}
	list := func() proto.PluginList { return proto.PluginList{Plugins: []proto.PluginInfo{info}} }
	d.on(proto.MethodPluginsList, func(proto.Frame) (any, *proto.Error) { return list(), nil })
	d.on(proto.MethodPluginsReload, func(proto.Frame) (any, *proto.Error) { return nil, &proto.Error{Code: proto.CodeBackend} })
	drain(t, m, m.openSettings("plugins"))
	expect(t, d, proto.MethodPluginsList, nil)
	mustContain(t, m, "[✓] Demo", "待重载", "运行 1.0", "文件 2.0", "重新加载插件", "所有客户端 · buildbox · demo")
	mustNotContain(t, m, "[✓] 重新加载插件", "[ ] 重新加载插件")
	press(t, m, key(tea.KeyEnter), key(tea.KeyDown))
	info.LoadError = "compile"
	press(t, m, key(tea.KeyEnter))
	var q proto.PluginReloadParams
	expect(t, d, proto.MethodPluginsReload, &q)
	require.That(t, q.ID == "demo")
	expect(t, d, proto.MethodPluginsList, nil)
	mustContain(t, m, "[✓] Demo", "重载失败", "仍在运行旧版", "Lua 语法错误")
	info.ActiveVersion, info.LoadError, info.SourceChanged = "2.0", "", false
	d.on(proto.MethodPluginsReload, func(proto.Frame) (any, *proto.Error) { return list(), nil })
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodPluginsReload, &q)
	mustContain(t, m, "运行 2.0", "文件 2.0")
	mustNotContain(t, m, "待重载", "仍在运行旧版")
	noQueuedRequest(t, d)
}
