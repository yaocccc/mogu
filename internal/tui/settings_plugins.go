package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// Only this visit owns the catalog. dropConnection closes all popups; the
// ordered request tag also keeps late replies out of a subsequent visit.
type pluginsPage struct {
	busy, invalidated bool
	list              *popup // saved catalog and viewport while editing one plugin
	sources           []proto.PluginUsageSource
}

func (m *Model) settingsPlugins(p *popup) tea.Cmd {
	d := &pluginsPage{}
	p.stash = d
	p.cancel = func(m *Model) tea.Cmd {
		if d.list == nil {
			return nil
		}
		p.options, p.selected, p.top = d.list.options, d.list.selected, d.list.top
		p.title, d.list = d.list.title, nil
		m.push(p)
		return nil
	}
	p.title = m.tr("Settings / Plugins", "设置 / 插件")
	p.help = m.tr("Enlarge to manage plugins", "放大窗口以管理插件")
	p.choose = func(m *Model, o option) tea.Cmd {
		m.push(p)
		_, local := o.data.(proto.PluginWidget)
		switch {
		case o.value == "refresh":
			return m.loadPluginSettings(p, d)
		case d.list != nil || local:
			return m.togglePluginSwitch(p, d, o)
		default:
			d.list = &popup{title: p.title, options: p.options, selected: p.selected, top: p.top}
			m.pluginDetail(p, d, o, "enabled")
		}
		return nil
	}
	p.extra = func(m *Model, p *popup, ch string) (tea.Cmd, bool) {
		if ch == "r" {
			return m.loadPluginSettings(p, d), true
		}
		return nil, false
	}
	m.push(p)
	return m.loadPluginSettings(p, d)
}

func (m *Model) togglePluginSwitch(p *popup, d *pluginsPage, o option) tea.Cmd {
	if d.busy {
		return nil
	}
	// The generic tiny-screen fallback cannot show the switch's scope.
	if g := m.lay.popup; g.active && (g.w < 30 || g.h < 9) {
		return nil
	}
	switch v := o.data.(type) {
	case proto.PluginWidget:
		return m.toggleSettingWidget(p, o, v)
	case proto.PluginUsageSource:
		return m.pluginSettingsCall(p, d, proto.MethodPluginsSetUsageSource, proto.PluginSetUsageSourceParams{
			ID: v.ID, InstanceID: v.InstanceID, Provider: v.Provider, Item: v.Item, Enabled: !v.Enabled,
		})
	case proto.PluginInfo:
		if o.value == "reload" {
			if v.Enabled && v.Available && slices.Contains(m.info.Features, proto.FeaturePluginReload) {
				return m.pluginSettingsCall(p, d, proto.MethodPluginsReload, proto.PluginReloadParams{ID: v.ID})
			}
			return nil
		}
		if v.Available || v.Enabled || v.Active {
			return m.pluginSettingsCall(p, d, proto.MethodPluginsSetEnabled, proto.PluginSetEnabledParams{
				ID: v.ID, Enabled: !v.Enabled && !v.Active,
			})
		}
	}
	return nil
}

func (m *Model) toggleSettingWidget(p *popup, o option, w proto.PluginWidget) tea.Cmd {
	if err := m.togglePluginWidget(w, p.settings.dashboard); err != nil {
		return m.fail(m.tr("Could not save: ", "保存失败：") + err.Error())
	}
	detail := m.widgetSettingName(w)
	if p.options[p.selected].value == o.value {
		p.options[p.selected].detail = detail
	}
	return m.notice(o.label + " · " + detail)
}

func (m *Model) widgetSettingName(w proto.PluginWidget) string {
	return render.Variant(m.widgetVisible(w), m.tr("Shown", "显示"), m.tr("Hidden", "隐藏"))
}

func (m *Model) pluginDetail(p *popup, d *pluginsPage, entry option, selected string) {
	v := entry.data.(proto.PluginInfo)
	p.title, p.selected, p.top = entry.label, 0, 0
	state := render.Variant(v.Enabled, m.tr("On", "已启用"), m.tr("Off", "未启用"))
	p.options = []option{{value: "enabled", label: m.tr("Plugin status", "插件开关"), detail: state, data: v, hint: entry.hint}}
	p.options = append(p.options, m.pluginWidgetOptions(v)...)
	if v.Enabled && v.Available && slices.Contains(m.info.Features, proto.FeaturePluginReload) {
		p.options = append(p.options, option{value: "reload", label: m.tr("Reload plugin", "重新加载插件"), detail: "↻", data: v,
			hint: m.tr("Reload only this plugin for all clients. Saved data is retained.", "仅重载此插件，影响所有客户端。已保存的数据会保留。")})
	}
	if v.Usage && !m.hasUsageSettings() {
		first := len(p.options)
		for _, s := range d.sources {
			if s.ID != v.ID {
				continue
			}
			// Neither the display label nor a provider identifies a quota item.
			key := fmt.Sprintf("usage/%q/%q/%q/%q", s.ID, s.InstanceID, s.Provider, s.Item)
			label := cmp.Or(line(s.Label), line(s.InstanceID+"-"+s.Item))
			p.options = append(p.options, option{value: key, data: s, label: label,
				detail: render.Variant(s.Enabled, m.tr("On", "开"), m.tr("Off", "关")),
				hint:   line(s.InstanceID + " / " + s.Provider + " / " + s.Item)})
		}
		if len(p.options) == first {
			p.options[0].hint = m.tr("No usage sources reported yet", "尚未上报用量来源") + "\n" + entry.hint
		}
	}
	p.selectValue(selected)
}

func (m *Model) pluginWarning(v proto.PluginInfo) string {
	switch {
	case v.LoadError != "" && v.Active:
		return m.tr("Reload failed · previous version running", "重载失败 · 仍在运行旧版")
	case !v.Available:
		if v.Active {
			return m.tr("No source · previous version running", "缺源 · 仍在运行旧版")
		}
		return m.tr("No source", "缺源")
	case v.Enabled && !v.Active:
		return m.tr("Not running", "未运行")
	case v.Active && !v.Enabled:
		return m.tr("Running", "运行中")
	case v.SourceChanged && v.ConfigChanged:
		return m.tr("Source and config changed · reload", "源码和配置已更改 · 待重载")
	case v.SourceChanged:
		return m.tr("Source changed · reload", "源码已更改 · 待重载")
	case v.ConfigChanged:
		return m.tr("Config changed · reload", "配置已更改 · 待重载")
	}
	return ""
}

func (m *Model) pluginDiagnostics(v proto.PluginInfo) string {
	var details []string
	if !slices.Contains(m.info.Features, proto.FeaturePluginReload) {
		if v.Active {
			return m.tr("Update and restart mogud for version checks and individual reloads.", "升级并重启 mogud 后可检查版本并单独重载。")
		}
		return ""
	}
	if v.LoadError != "" {
		reason := m.tr("Load failed", "加载失败")
		switch v.LoadError {
		case "source":
			reason = m.tr("Check source and permissions", "请检查源码和文件权限")
		case "config":
			reason = m.tr("Check plugins/config.json", "请检查 plugins/config.json")
		case "compile":
			reason = m.tr("Lua syntax error", "Lua 语法错误")
		case "setup":
			reason = m.tr("Setup failed", "初始化失败")
		}
		details = append(details, reason)
	}
	if v.Active {
		details = append(details, m.tr("Running ", "运行 ")+cmp.Or(line(v.ActiveVersion), "—"))
	}
	if v.Available {
		details = append(details, m.tr("File ", "文件 ")+cmp.Or(line(v.Version), "—"))
	}
	return strings.Join(details, " · ")
}

func (m *Model) showPluginSettings(p *popup, catalog proto.PluginList, status string) {
	d := p.stash.(*pluginsPage)
	d.sources = catalog.UsageSources
	list := cmp.Or(d.list, p)
	selected, _ := list.chosen()
	list.options = nil
	for _, v := range catalog.Plugins {
		id := line(v.ID)
		name := cmp.Or(line(v.Name), id)
		if !strings.EqualFold(name, id) {
			name += " · " + id
		}
		description := line(v.Description)
		state := render.Variant(v.Enabled, m.tr("On", "开"), m.tr("Off", "关"))
		if v.LoadError != "" {
			state = m.tr("Failed", "失败")
		} else if v.SourceChanged || v.ConfigChanged {
			state = m.tr("Changed", "待重载")
		}
		list.options = append(list.options, option{value: "lua/" + v.ID, data: v, label: name, detail: state,
			hint: cmp.Or(m.tr(description, line(v.DescriptionZh)), description, m.tr("No description", "暂无描述"))})
	}
	if len(list.options) == 0 {
		hint := m.tr("Press r to refresh the daemon's plugins", "按 r 刷新当前 daemon 的插件列表")
		if status == "" {
			hint = m.tr("Place trusted scripts in <state-dir>/plugins/ on the daemon host, then press r", "在 daemon 主机的 <状态目录>/plugins/ 放入可信脚本后按 r 刷新")
		}
		list.options = []option{{value: "refresh", label: cmp.Or(status, m.tr("No plugins found", "未发现插件")), hint: hint}}
		if status != "" && !m.hasUsageSettings() {
			// The local control remains available on legacy and offline daemons.
			w := proto.PluginWidget{Kind: "meter", ID: config.QuotaPluginID}
			for _, widget := range m.pluginWidgets() {
				if widget.Kind == "meter" && (widget.ID == config.LegacyQuotaPluginID || widget.ID == config.QuotaPluginID) {
					w = widget
					if w.ID == config.QuotaPluginID {
						break
					}
				}
			}
			o := option{value: widgetKey(w), data: w, label: m.tr("Dashboard · QUOTA", "首页 · QUOTA"), detail: m.widgetSettingName(w),
				hint: m.tr("Show this card on the Dashboard", "在首页显示此卡片")}
			list.options = append(list.options, o)
		}
	}
	list.selected = 0
	list.selectValue(selected.value)
	if d.list != nil {
		// Resolve by ID on every refresh: an old index may refer to another plugin.
		entry, _ := list.chosen()
		if entry.value == selected.value {
			o, _ := p.chosen()
			m.pluginDetail(p, d, entry, o.value)
		} else {
			p.title, p.options, p.selected, p.top = list.title, list.options, 0, 0
			d.list = nil
		}
	}
}

func (m *Model) loadPluginSettings(p *popup, d *pluginsPage) tea.Cmd {
	if d.busy {
		return nil
	}
	switch {
	case m.conn == nil:
		m.showPluginSettings(p, proto.PluginList{}, m.tr("Disconnected", "未连接 daemon"))
	case !slices.Contains(m.info.Features, proto.FeaturePluginSettings):
		m.showPluginSettings(p, proto.PluginList{}, m.tr("Update mogud to manage plugins", "请升级 mogud 以管理插件"))
	default:
		if len(p.options) == 0 {
			m.showPluginSettings(p, proto.PluginList{}, m.tr("Loading…", "加载中…"))
		}
		return m.pluginSettingsCall(p, d, proto.MethodPluginsList, nil)
	}
	return nil
}

func (m *Model) pluginSettingsCall(p *popup, d *pluginsPage, method string, params any) tea.Cmd {
	m.popupVersion++
	p.version, d.busy = m.popupVersion, true
	return m.call(request{method: method, version: p.version}, params)
}

func (m *Model) pluginSettingsChanged() tea.Cmd {
	p := m.findPopup("setting")
	if p == nil {
		return nil
	}
	d, ok := p.stash.(*pluginsPage)
	if !ok {
		return nil
	}
	if d.busy {
		d.invalidated = true
		return nil
	}
	return m.loadPluginSettings(p, d)
}

func (m *Model) pluginSettingsReply(r request, msg client.Message) (tea.Cmd, error) {
	p := m.findPopup("setting")
	if p == nil || p.version != r.version {
		return nil, nil
	}
	d, ok := p.stash.(*pluginsPage)
	if !ok || !d.busy {
		return nil, nil
	}
	d.busy = false
	if msg.Error != nil {
		d.invalidated = false
		if r.method == proto.MethodPluginsReload {
			return tea.Batch(m.warn(m.tr("Reload not confirmed · refreshing status", "重载未确认 · 正在刷新状态")), m.loadPluginSettings(p, d)), nil
		}
		status := m.tr("List failed · r retry", "列表获取失败 · r 重试")
		if r.method != proto.MethodPluginsList {
			status = m.tr("Change unconfirmed · r refresh", "更改未确认 · r 刷新")
		}
		m.showPluginSettings(p, proto.PluginList{}, status)
		return nil, nil
	}
	// A successful write returns the list after its own plugins.changed, so
	// that event is already reflected. Only a read can be stale.
	if d.invalidated && r.method == proto.MethodPluginsList {
		d.invalidated = false
		return m.loadPluginSettings(p, d), nil // only re-read, never resend a write
	}
	d.invalidated = false
	return receiveJSON(msg.Result, func(v proto.PluginList) tea.Cmd {
		m.showPluginSettings(p, v, "")
		if r.method == proto.MethodPluginsReload {
			return m.notice(m.tr("Plugin reloaded", "插件已重载"))
		}
		return nil
	})
}

func (m *Model) pluginSettingsHelp(p *popup, d *pluginsPage) string {
	cancel := m.keyLabel("tui.select.cancel")
	verb := m.tr(" change", " 调整")
	o := p.options[p.selected]
	if v, ok := o.data.(proto.PluginInfo); ok {
		verb = m.tr(" open", " 打开")
		if o.value == "enabled" {
			verb = render.Variant(v.Enabled || v.Active, m.tr(" disable", " 停用"), m.tr(" enable", " 启用"))
		} else if o.value == "reload" {
			verb = m.tr(" reload", " 重载")
		}
	} else if s, ok := o.data.(proto.PluginUsageSource); ok {
		verb = render.Variant(s.Enabled, m.tr(" disable", " 停用"), m.tr(" enable", " 启用"))
	} else if o.value == "refresh" {
		verb = m.tr(" refresh", " 刷新")
	}
	confirm := m.keyLabel("tui.select.confirm")
	help := confirm + verb + m.tr(" · r refresh", " · r 刷新")
	if d.busy {
		help = m.tr("Syncing…", "同步中…")
	} else if o.value == "refresh" {
		help = confirm + verb
	}
	return help + " · " + cancel + render.Variant(d.list != nil, m.tr(" back", " 返回"), m.tr(" close", " 关闭"))
}

// Leave the scope and at least one hint line visible while switches scroll.
func settingSwitchRoom(height int) int {
	if height >= 7 {
		height-- // divider
	}
	return max(1, height-2)
}

// Settings target the chat daemon, which can differ from the sidebar's host.
func (m *Model) settingsHost() string {
	key := m.daemonKey()
	if m.workspace != nil {
		if label := m.hostNames([]*daemonScope{m.workspace}, true)[key]; label != "" {
			return label
		}
	}
	return m.hostLabel(key, m.daemonURL, m.info.Hostname, m.opts.DaemonLocal)
}

func (m *Model) pluginSettingRows(p *popup, entry option, g *popupGeom, width, height int) []string {
	t := m.opts.Theme
	g.optionRight = g.optionLeft + width
	rows := m.settingRows(p, *g, width, true)
	v, detail := entry.data.(proto.PluginInfo)
	if detail {
		g.pluginRows = p.options[g.first : g.first+g.rows]
	} else if p.options[0].value != "refresh" {
		return rows // step-by-step catalog on narrow screens
	}

	if height >= 7 {
		rows = append(rows, paint(strings.Repeat("─", width), t.Border))
	}
	o := p.options[p.selected]
	title, hint := m.tr("This TUI only", "仅本机 TUI"), o.hint
	if detail {
		if warning := m.pluginWarning(v); warning != "" && height-len(rows) > 2 {
			rows = append(rows, bold(ansi.Truncate(warning, width, "…"), t.Warning))
		}
		if _, source := o.data.(proto.PluginUsageSource); source {
			title = m.tr("Daemon usage", "daemon 用量来源")
		} else if o.value == "enabled" || o.value == "reload" {
			title = m.tr("All clients", "所有客户端")
			if len(v.ToolViewRPCs) > 0 {
				hint = m.tr("Subsession RPC: ", "子会话 RPC：") + line(strings.Join(v.ToolViewRPCs, ", ")) + "\n" + hint
			}
			if len(v.ToolViews) > 0 {
				hint = m.tr("Tool views: ", "工具视图：") + line(strings.Join(v.ToolViews, ", ")) + "\n" + hint
			}
			if diagnostic := m.pluginDiagnostics(v); diagnostic != "" {
				hint = diagnostic + "\n" + hint
			}
			if !v.Usage && len(p.options) == 1 {
				hint += "\n" + m.tr("No additional settings", "暂无其他配置")
			}
		} else {
			// Keep a local option's guidance ahead of long descriptions.
			hint += "\n" + entry.hint
		}
		if _, local := o.data.(proto.PluginWidget); !local {
			if host := m.settingsHost(); host != "" {
				title += " · " + host
			}
		}
		title += " · " + line(v.ID)
	} else if o.value == "refresh" {
		title = m.tr("Daemon plugins", "daemon 插件")
	}
	return m.settingSwitchDetails(rows, title, hint, width, height)
}

func (m *Model) settingSwitchDetails(rows []string, title, hint string, width, height int) []string {
	t := m.opts.Theme
	titles := paintWrapped(nil, title, width, t.Accent)
	if len(rows)+len(titles) >= height {
		// Leave one line for the source or hint even in a short window.
		rows = append(rows, paint(ansi.Truncate(title, width, "…"), t.Accent))
	} else {
		rows = append(rows, titles...)
	}
	lines := wrapText(hint, width)
	if n := height - len(rows); n > 0 && len(lines) > n {
		lines = lines[:n]
		lines[n-1] = ansi.Truncate(lines[n-1]+"…", width, "…")
	}
	for _, s := range lines {
		rows = append(rows, paint(s, t.Muted))
	}
	return rows
}
