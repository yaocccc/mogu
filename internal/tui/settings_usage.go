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

// Only the current visit owns the snapshot. The popup version distinguishes
// requests even when switching groups reuses the same settings popup.
type usagePage struct {
	busy, invalidated bool
	target            string // complete daemon label shown in this visit's frame
}

func (m *Model) hasUsageSettings() bool {
	return slices.Contains(m.info.Features, proto.FeatureUsageSettings)
}

func (m *Model) settingsUsage(p *popup) tea.Cmd {
	d := &usagePage{}
	p.stash = d
	p.title = m.tr("Settings / Quota", "设置 / 额度")
	p.help = m.tr("Enlarge to manage quota", "放大窗口以管理额度")
	p.options = []option{{label: m.tr("Loading…", "加载中…"), disabled: true}}
	p.choose = func(m *Model, o option) tea.Cmd {
		m.push(p)
		if g := m.lay.popup; d.busy || g.active && (g.w < 30 || g.h < 9) {
			return nil // the tiny fallback cannot show which daemon will change
		}
		switch v := o.data.(type) {
		case proto.PluginWidget:
			return m.toggleSettingWidget(p, o, v)
		case bool:
			return m.usageSettingsCall(p, d, proto.MethodUsageSetEnabled, proto.UsageSetEnabledParams{Enabled: !v})
		case proto.UsageSource:
			return m.usageSettingsCall(p, d, proto.MethodUsageSetSource, proto.UsageSetSourceParams{
				InstanceID: v.InstanceID, Provider: v.Provider, Item: v.Item, Enabled: !v.Enabled,
			})
		}
		return m.usageSettingsCall(p, d, proto.MethodUsageSettings, nil)
	}
	p.extra = func(m *Model, p *popup, ch string) (tea.Cmd, bool) {
		if ch == "r" {
			return m.usageSettingsCall(p, d, proto.MethodUsageSettings, nil), true
		}
		return nil, false
	}
	m.push(p)
	return m.usageSettingsCall(p, d, proto.MethodUsageSettings, nil)
}

func (m *Model) usageSettingsCall(p *popup, d *usagePage, method string, params any) tea.Cmd {
	if d.busy {
		return nil
	}
	if m.conn == nil || !m.hasUsageSettings() {
		p.options = []option{{label: m.tr("Disconnected", "未连接 daemon"), disabled: true}}
		p.selected = 0
		return nil
	}
	if method != proto.MethodUsageSettings && (d.target == "" || d.target != m.settingsHost()) {
		return nil // never write before this page has shown the current daemon
	}
	m.popupVersion++
	p.version, d.busy = m.popupVersion, true
	return m.call(request{method: method, version: p.version}, params)
}

func (m *Model) usageSettingsChanged() tea.Cmd {
	p := m.findPopup("setting")
	if p == nil {
		return nil
	}
	d, ok := p.stash.(*usagePage)
	if !ok {
		return nil
	}
	if d.busy {
		d.invalidated = true
		return nil
	}
	return m.usageSettingsCall(p, d, proto.MethodUsageSettings, nil)
}

func (m *Model) usageSettingsReply(r request, msg client.Message) tea.Cmd {
	p := m.findPopup("setting")
	if p == nil || p.version != r.version {
		return nil
	}
	d, ok := p.stash.(*usagePage)
	if !ok || !d.busy {
		return nil
	}
	d.busy = false
	if d.invalidated {
		// Even a write reply can predate another client's change. Coalesce
		// invalidations into one fresh read, never replay a write.
		d.invalidated = false
		return m.usageSettingsCall(p, d, proto.MethodUsageSettings, nil)
	}
	v, err := decode[proto.UsageSettings](msg.Result)
	if msg.Error != nil || err != nil || v.Sources == nil {
		status := m.tr("Load failed · r retry", "获取失败 · r 重试")
		if r.method != proto.MethodUsageSettings {
			status = m.tr("Change unconfirmed · r refresh", "更改未确认 · r 刷新")
		}
		p.options = []option{{value: "refresh", label: status}}
		p.selected = 0
		return nil
	}
	m.showUsageSettings(p, v)
	return nil
}

func (m *Model) showUsageSettings(p *popup, v proto.UsageSettings) {
	selected, _ := p.chosen()
	state := func(on bool) string { return render.Variant(on, m.tr("On", "开"), m.tr("Off", "关")) }
	hint := m.tr("When enabled, new quota sources are discovered automatically.", "开启后自动发现新的额度来源。")
	if !v.Available {
		hint = m.tr("Quota tracking is unavailable on this daemon (e.g. --no-plan-usage).", "当前 daemon 的额度跟踪不可用（例如使用了 --no-plan-usage）。")
	} else if v.Enabled && len(v.Sources) == 0 {
		hint = m.tr("No sources yet. New sources appear automatically.", "暂无额度来源，发现新来源后会自动显示。")
	}
	w := proto.PluginWidget{Kind: "meter", ID: config.QuotaPluginID}
	p.options = []option{
		{value: "enabled", label: m.tr("Track quota", "额度跟踪"), detail: state(v.Enabled), hint: hint, disabled: !v.Available, data: v.Enabled},
		{value: widgetKey(w), label: m.tr("Show on Dashboard", "首页显示额度"), detail: m.widgetSettingName(w), data: w,
			hint: m.tr("Hiding this card does not affect the sidebar or other clients.", "隐藏首页卡片不会影响侧栏或其他客户端。")},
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
	if _, local := o.data.(proto.PluginWidget); local {
		return m.tr("This TUI only", "仅本机 TUI")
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
