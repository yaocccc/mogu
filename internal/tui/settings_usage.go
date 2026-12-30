package tui

import (
	"cmp"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
)

const actDaemonSettings = "daemonSettings"

// Only the current visit owns the snapshot. The popup version distinguishes
// requests even when switching groups reuses the same settings popup.
type daemonSettingsPage struct {
	read              string
	backend           *backendToolsState
	delegate          *delegateDraft
	list              *popup // saved catalog and viewport while editing an entry
	busy, invalidated bool
	target            string // complete daemon label shown in this visit's frame
}

func (d *daemonSettingsPage) isPlugins() bool { return d.read == proto.MethodPluginsList }

func (m *Model) settingsUsage(p *popup) tea.Cmd {
	return m.openDaemonSettings(p, &daemonSettingsPage{read: proto.MethodUsageSettings})
}

func (m *Model) openDaemonSettings(p *popup, d *daemonSettingsPage) tea.Cmd {
	p.stash = d
	p.cancel = func(m *Model) tea.Cmd {
		if d.list == nil {
			return nil
		}
		p.title, p.options, p.selected, p.top = d.list.title, d.list.options, d.list.selected, d.list.top
		d.list, d.delegate = nil, nil
		m.push(p)
		return nil
	}
	p.options = []option{{label: m.tr("Loading…", "加载中…"), disabled: true}}
	switch {
	case d.isPlugins():
		p.title = m.tr("Settings / Plugins", "设置 / 插件")
		p.help = m.tr("Enlarge to manage plugins", "放大窗口以管理插件")
		if m.conn != nil {
			m.showPluginSettings(p, d, proto.PluginList{}, m.tr("Loading…", "加载中…"))
		}
	case d.read == proto.MethodDelegatesList:
		p.title = m.tr("Settings / Subagents", "设置 / 子会话")
		p.help = m.tr("Enlarge to manage subagents", "放大窗口以管理子会话")
	case d.backend != nil:
		p.title = m.tr("Settings / Backend tools", "设置 / 后端工具")
		p.help = m.tr("Enlarge to manage tools", "放大窗口以管理工具")
	default:
		p.title = m.tr("Settings / Quota", "设置 / 额度")
		p.help = m.tr("Enlarge to manage quota", "放大窗口以管理额度")
	}
	p.choose = func(m *Model, o option) tea.Cmd {
		m.push(p)
		if d.isPlugins() {
			switch {
			case o.value == "refresh":
				return m.daemonSettingsCall(p, d, d.read, nil)
			case d.list != nil:
				return m.togglePluginSwitch(p, d, o)
			default:
				d.list = &popup{title: p.title, options: p.options, selected: p.selected, top: p.top}
				m.pluginDetail(p, o, "enabled")
			}
			return nil
		}
		if g := m.lay.popup; d.busy || g.active && (g.w < 30 || g.h < 9) {
			return nil // the tiny fallback cannot show which daemon will change
		}
		if d.read == proto.MethodDelegatesList && o.value != "refresh" {
			return m.chooseDelegate(p, d, o)
		}
		switch v := o.data.(type) {
		case proto.BackendToolSettings:
			m.backendToolDetail(p, d, v, o.label)
			return nil
		case backendToolRow:
			return m.chooseBackendTool(p, d, v)
		case bool:
			return m.daemonSettingsCall(p, d, proto.MethodUsageSetEnabled, proto.UsageSetEnabledParams{Enabled: !v})
		case proto.UsageSource:
			return m.daemonSettingsCall(p, d, proto.MethodUsageSetSource, proto.UsageSetSourceParams{
				InstanceID: v.InstanceID, Provider: v.Provider, Item: v.Item, Enabled: !v.Enabled,
			})
		}
		return m.daemonSettingsCall(p, d, d.read, nil)
	}
	p.extra = func(m *Model, p *popup, ch string) (tea.Cmd, bool) {
		if ch == "r" && p.delegateInput() == nil || ch == "f5" && d.read == proto.MethodDelegatesList {
			return m.daemonSettingsCall(p, d, d.read, nil), true
		}
		return nil, false
	}
	m.push(p)
	return m.daemonSettingsCall(p, d, d.read, nil)
}

func (m *Model) daemonSettingsCall(p *popup, d *daemonSettingsPage, method string, params any) tea.Cmd {
	if d.busy {
		return nil
	}
	if m.conn == nil {
		if d.isPlugins() {
			m.showPluginSettings(p, d, proto.PluginList{}, m.tr("Disconnected", "未连接 daemon"))
		} else {
			p.options = []option{{label: m.tr("Disconnected", "未连接 daemon"), disabled: true}}
			p.selected = 0
		}
		return nil
	}
	if !d.isPlugins() && method != d.read && (d.target == "" || d.target != m.settingsHost()) {
		return nil // never write before this page has shown the current daemon
	}
	if d.delegate != nil {
		// A background read may finish while the user is typing, but a
		// successful write replaces the draft with the refreshed catalog.
		d.delegate.saving = method == proto.MethodDelegatesUpdate
	}
	m.popupVersion++
	p.version, d.busy = m.popupVersion, true
	return m.call(request{method: method, action: actDaemonSettings, version: p.version}, params)
}

func (m *Model) daemonSettingsChanged(read string) tea.Cmd {
	p := m.findPopup("setting")
	if p == nil {
		return nil
	}
	d, ok := p.stash.(*daemonSettingsPage)
	if !ok || d.read != read {
		return nil
	}
	if d.busy {
		d.invalidated = true
		return nil
	}
	return m.daemonSettingsCall(p, d, d.read, nil)
}

func (m *Model) daemonSettingsReply(r request, msg client.Message) (tea.Cmd, error) {
	// The file may already have changed. Report the failure even after navigation
	// or an invalidation, but only refresh the page that initiated the write.
	hookFailed := r.method == proto.MethodBackendSetToolHook && msg.Error != nil
	if hookFailed {
		m.warn(m.tr("Hook change unconfirmed · check Backend tools", "Hook 更改未确认，请检查后端工具设置"))
	}
	p := m.findPopup("setting")
	if p == nil || p.version != r.version {
		return nil, nil
	}
	d, ok := p.stash.(*daemonSettingsPage)
	if !ok || !d.busy {
		return nil, nil
	}
	d.busy = false
	if d.read == proto.MethodDelegatesList && (!d.invalidated || r.method != d.read) {
		m.showDelegateList(p, d, msg, r.method != d.read)
		if d.delegate != nil {
			d.delegate.saving = false
			m.delegateFields(p, d)
		}
		if !d.invalidated {
			return nil, nil
		}
	}
	if d.isPlugins() {
		if msg.Error != nil {
			d.invalidated = false
			if r.method == proto.MethodPluginsReload {
				return tea.Batch(m.warn(m.tr("Reload not confirmed · refreshing status", "重载未确认 · 正在刷新状态")), m.daemonSettingsCall(p, d, d.read, nil)), nil
			}
			status := m.tr("List failed · r retry", "列表获取失败 · r 重试")
			if r.method != d.read {
				status = m.tr("Change unconfirmed · r refresh", "更改未确认 · r 刷新")
			}
			m.showPluginSettings(p, d, proto.PluginList{}, status)
			return nil, nil
		}
		// A successful write returns the list after its own plugins.changed, so
		// that event is already reflected. Only a read can be stale.
		if d.invalidated && r.method == d.read {
			d.invalidated = false
			return m.daemonSettingsCall(p, d, d.read, nil), nil // only re-read, never resend a write
		}
		d.invalidated = false
		return receiveJSON(msg.Result, func(v proto.PluginList) tea.Cmd {
			m.showPluginSettings(p, d, v, "")
			if r.method == proto.MethodPluginsReload {
				return m.notice(m.tr("Plugin reloaded", "插件已重载"))
			}
			return nil
		})
	}
	if d.invalidated || hookFailed {
		// Even a write reply can predate another client's change. Coalesce
		// invalidations into one fresh read, never replay a write.
		d.invalidated = false
		return m.daemonSettingsCall(p, d, d.read, nil), nil
	}
	if msg.Error == nil {
		if d.backend != nil {
			if v, err := decode[proto.BackendTools](msg.Result); err == nil && v.Instances != nil {
				m.showBackendTools(p, d, v)
				return nil, nil
			}
		} else if v, err := decode[proto.UsageSettings](msg.Result); err == nil && v.Sources != nil {
			m.showUsageSettings(p, v)
			return nil, nil
		}
	}
	if d.backend != nil {
		d.backend.remember(p)
	}

	status := m.tr("Load failed · r retry", "获取失败 · r 重试")
	if r.method != d.read {
		status = m.tr("Change unconfirmed · r refresh", "更改未确认 · r 刷新")
	}
	p.options = []option{{value: "refresh", label: status}}
	if d.backend != nil && d.list != nil {
		// Back must not expose a stale catalog after an unconfirmed change.
		d.list.options, d.list.selected = []option{p.options[0]}, 0
		p.options[0].hint = d.backend.selected.identity
	}
	p.selected = 0
	return nil, nil
}

func (m *Model) showUsageSettings(p *popup, v proto.UsageSettings) {
	selected, _ := p.chosen()
	state := func(on bool) string { return render.Variant(on, m.tr("On", "开"), m.tr("Off", "关")) }
	hint := m.tr("When enabled, new quota sources are discovered automatically.", "开启后自动发现新的额度来源。")
	if !v.Available {
		hint = m.tr("Quota tracking is unavailable on this daemon.\nCheck for --no-plan-usage.", "当前 daemon 的额度跟踪不可用。\n请检查 --no-plan-usage 参数。")
	} else if v.Enabled && len(v.Sources) == 0 {
		hint = m.tr("No sources yet. New sources appear automatically.", "暂无额度来源，发现新来源后会自动显示。")
	}
	p.options = []option{
		{value: "enabled", label: m.tr("Track quota", "额度跟踪"), detail: state(v.Enabled), hint: hint, disabled: !v.Available, data: v.Enabled},
	}
	for _, s := range v.Sources {
		key := fmt.Sprintf("source/%q/%q/%q", s.InstanceID, s.Provider, s.Item)
		label := cmp.Or(line(s.Label), line(s.Item))
		if id := line(s.InstanceID); id != "" && label != id && !strings.HasPrefix(label, id+"-") {
			label = id + " · " + label
		}
		p.options = append(p.options, option{value: key, label: label, detail: state(s.Enabled), data: s, disabled: !v.Available,
			hint: line(s.Item + " / " + s.InstanceID + " / " + s.Provider)})
	}
	p.selected = 0
	p.selectValue(selected.value)
	if _, source := selected.data.(proto.UsageSource); source && p.selected == 0 {
		// Keep Enter on an inert row until the user moves or the source returns.
		p.selected = len(p.options)
		p.options = append(p.options, option{value: selected.value, data: selected.data, disabled: true,
			label: m.tr("Source removed", "来源已移除"), hint: m.tr("Select another setting.", "请选择其他设置。")})
	}
}

func (m *Model) usageScope(o option, width int) string {
	if o.disabled && o.data != nil {
		return m.tr("Unavailable · read-only", "不可用 · 只读")
	}
	title := m.tr("All clients", "所有客户端")
	if _, source := o.data.(proto.UsageSource); source {
		full := title + m.tr(" · Quota source", " · 额度来源")
		if ansi.StringWidth(full) <= width {
			return full
		}
	}
	return title
}
