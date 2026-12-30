package tui

import (
	"fmt"
	"regexp"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
)

var backendToolName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,127}$`)

type backendToolsState struct {
	selected backendToolRow
	drafts   map[string]string
}

type backendToolRow struct {
	id, tool, identity     string
	disabled, hookRequired bool
	hook                   *proto.BackendToolHook
}

func (s *backendToolsState) remember(p *popup) {
	if o, ok := p.chosen(); ok {
		switch row := o.data.(type) {
		case backendToolRow:
			s.selected = row
		case proto.BackendToolSettings:
			s.selected = backendToolRow{id: row.InstanceID, identity: o.hint}
		}
	}
}

func (m *Model) settingsBackendTools(p *popup) tea.Cmd {
	return m.openDaemonSettings(p, &daemonSettingsPage{
		read:    proto.MethodBackendTools,
		backend: &backendToolsState{drafts: make(map[string]string)},
	})
}

func (m *Model) chooseBackendTool(p *popup, d *daemonSettingsPage, row backendToolRow) tea.Cmd {
	if row.hook != nil {
		return m.reviewToolHook(p, d, row)
	}
	set := func(m *Model, name string) tea.Cmd {
		return m.daemonSettingsCall(p, d, proto.MethodBackendSetToolDisabled, proto.BackendSetToolDisabledParams{InstanceID: row.id, Tool: name, Disabled: !row.disabled})
	}
	if row.tool != "" {
		return set(m, row.tool)
	}
	if d.target == "" || d.target != m.settingsHost() {
		return nil
	}
	version := p.version
	input := m.prompt("", m.tr("Disable tool · ", "禁用工具 · ")+row.identity, m.tr("Exact tool name", "准确工具名"), d.backend.drafts[row.id], nil)
	input.submit = func(m *Model, _ string) tea.Cmd {
		// The generic prompt callback trims whitespace. Validate the exact input instead.
		name := input.edit.Value()
		if !backendToolName.MatchString(name) {
			input.message = m.tr("Use 1–128 ASCII letters, digits or _ ; . : - allowed after the first character.", "请输入 1–128 个 ASCII 字母、数字或下划线；非首字符也可用 . : -。")
			m.push(input)
			return nil
		}
		d.backend.drafts[row.id] = name
		// A refresh while editing requires reselecting the instance before writing.
		if p.stash != d || p.version != version {
			return nil
		}
		return set(m, name)
	}
	return nil
}

func (m *Model) toolHookLabels(h proto.BackendToolHook) (label, status string) {
	switch h.Problem {
	case "":
		if h.Installed {
			return m.tr("Uninstall Hook…", "卸载 Hook…"), m.tr("Installed", "已安装")
		}
		return m.tr("Install Hook…", "安装 Hook…"), m.tr("Not installed", "未安装")
	case "runtime_missing":
		status = m.tr("Runtime missing", "缺少运行环境")
		if h.Installed {
			return m.tr("Uninstall Hook…", "卸载 Hook…"), status
		}
	case "conflict":
		status = m.tr("Name conflict", "同名冲突")
	default:
		status = m.tr("Unavailable", "不可用")
	}
	return m.tr("Hook details…", "Hook 详情…"), status
}

func (m *Model) reviewToolHook(p *popup, d *daemonSettingsPage, row backendToolRow) tea.Cmd {
	if d.target == "" || d.target != m.settingsHost() || m.conn == nil {
		return nil
	}
	h := *row.hook
	target := m.tr("Daemon: ", "主机：") + line(d.target) + " · " + row.identity + "\n" + render.Clean(h.Path)
	if h.Path == "" || h.Problem != "" && !(h.Installed && h.Problem == "runtime_missing") {
		_, status := m.toolHookLabels(h)
		details := newPopup(kindText, "Hook · "+status)
		details.tag = "tool-hook"
		details.message = target + "\n\n" + m.tr("Cannot safely change the Hook. Check the configuration on this host.", "无法安全修改 Hook，请检查主机上的配置。")
		m.push(details)
		return nil
	}
	action, label := "install", m.tr("Install", "安装")
	if h.Installed {
		action, label = "uninstall", m.tr("Uninstall", "卸载")
	}
	version, gen := p.version, m.generation
	message := target + "\n\n" + m.tr(
		"Back up the existing file and change only Mogu’s built-in entry. This affects all instances sharing this file on their next process start.",
		"如文件已存在，会先备份。只修改 Mogu 内置条目，影响共享该文件的所有实例，仅对后续新进程生效。")
	confirm := m.confirm("", label+" Hook?", message, func(m *Model) tea.Cmd {
		current, ok := p.chosen()
		if !ok || current.value != "hook" || current.data != row || m.generation != gen ||
			m.top() != p || p.stash != d || p.version != version || m.conn == nil || d.target != m.settingsHost() {
			return m.warn(m.tr("Settings changed · Review the Hook again", "设置已变化，请重新确认 Hook"))
		}
		return m.daemonSettingsCall(p, d, proto.MethodBackendSetToolHook, proto.BackendSetToolHookParams{
			InstanceID: row.id, Action: action, ConfirmPath: h.Path,
		})
	})
	confirm.tag = "tool-hook"
	confirm.warning = m.tr("Tools stay visible. A missing or failed Hook may allow execution.", "工具仍对模型可见，Hook 未运行或失败时可能放行。")
	confirm.options = []option{confirm.options[1], {value: "yes", label: label, disabled: true}}
	return nil
}

func backendToolsReadOnly(inst proto.BackendToolSettings) bool {
	return !inst.CustomNames && len(inst.Tools) == 0 && len(inst.DisabledTools) == 0
}

func (m *Model) showBackendTools(p *popup, d *daemonSettingsPage, v proto.BackendTools) {
	s := d.backend
	s.remember(p)
	list := p
	if d.list != nil {
		list = d.list
	}
	list.options, list.selected = nil, 0
	found := s.selected.id == ""
	for _, inst := range v.Instances {
		if inst.Pending != nil {
			inst.BackendToolPreferences = *inst.Pending
		}
		id := inst.InstanceID
		identity := line(id)
		if label := line(inst.Label); label != "" && label != identity {
			identity = label + " (" + identity + ")"
		}
		if slices.Contains(inst.DisabledTools, s.drafts[id]) {
			delete(s.drafts, id)
		}
		if id == s.selected.id {
			list.selected, found = len(list.options), true
		}
		status := fmt.Sprintf(m.tr("%d disabled", "已禁用 %d"), len(inst.DisabledTools))
		if backendToolsReadOnly(inst) {
			status = m.tr("Read-only", "只读")
		} else if inst.Pending != nil {
			status = m.tr("Hook required", "需启用 Hook")
		}
		list.options = append(list.options, option{value: "instance/" + id, label: identity, detail: status, hint: identity, data: inst})
	}
	if len(list.options) == 0 {
		list.options = []option{{label: m.tr("No backend instances · r refresh", "暂无后端实例 · r 刷新"), disabled: true}}
	} else if !found {
		list.selected = len(list.options)
		list.options = append(list.options, option{disabled: true, label: s.selected.identity + m.tr(" · Selection removed", " · 所选项已移除")})
	}
	if d.list != nil {
		entry := list.options[list.selected]
		if inst, ok := entry.data.(proto.BackendToolSettings); ok {
			m.backendToolDetail(p, d, inst, entry.label)
		} else {
			p.title, p.options, p.selected, p.top = list.title, list.options, list.selected, list.top
			d.list = nil
		}
	}
}

func (m *Model) backendToolDetail(p *popup, d *daemonSettingsPage, inst proto.BackendToolSettings, identity string) {
	restore := d.list != nil
	if !restore {
		d.list = &popup{title: p.title, options: p.options, selected: p.selected, top: p.top}
		p.top = 0
	}
	p.options, p.selected = nil, 0
	id := inst.InstanceID
	found := !restore
	add := func(name, label, detail, hint string, disabled bool) {
		row := backendToolRow{id: id, tool: name, identity: identity, disabled: disabled, hookRequired: inst.Pending != nil}
		if restore && d.backend.selected.hook == nil && name == d.backend.selected.tool {
			found = true
			p.selected = len(p.options)
		}
		if hint != "" {
			hint = " · " + hint
		}
		p.options = append(p.options, option{value: "tool/" + name, label: label, detail: detail, hint: identity + hint, data: row})
	}
	excluded := m.tr("Disabled", "已禁用")
	if inst.Pending != nil {
		excluded = m.tr("Pending", "待生效")
	}
	for _, name := range inst.Tools {
		disabled := slices.Contains(inst.DisabledTools, name)
		state := m.tr("Not excluded", "未排除")
		if disabled {
			state = excluded
		}
		hint := line(name)
		if inst.CustomNames {
			hint += m.tr(" · suggested name", " · 建议名称")
		}
		add(name, line(name), state, hint, disabled)
	}
	for _, name := range inst.DisabledTools {
		if !slices.Contains(inst.Tools, name) {
			add(name, line(name), excluded, line(name)+m.tr(" · remove exclusion", " · 移除排除项"), true)
		}
	}
	if inst.CustomNames {
		add("", m.tr("Disable by name…", "按名称禁用…"), "", m.tr("Suggestions only · enter an exact name", "列表仅供参考 · 输入准确名称"), false)
	}
	if !found && inst.CustomNames && d.backend.selected.hook == nil {
		// Removing a custom exclusion drops its row. Stay on the name prompt, not another tool.
		p.selected = len(p.options) - 1
		found = true
	}
	if h := inst.Hook; h != nil {
		if restore && d.backend.selected.hook != nil {
			p.selected, found = len(p.options), true
		}
		label, status := m.toolHookLabels(*h)
		p.options = append(p.options, option{value: "hook", label: label, detail: status, hint: render.Clean(h.Path),
			data: backendToolRow{id: id, identity: identity, hook: h, hookRequired: inst.Pending != nil}})
	}
	if len(p.options) == 0 {
		p.options = []option{{label: m.tr("Read-only", "只读"), hint: identity, data: inst, disabled: true}}
		return
	}
	if !found {
		p.selected = len(p.options)
		p.options = append(p.options, option{disabled: true, label: m.tr("Selection removed", "所选项已移除"), hint: identity})
	}
}
