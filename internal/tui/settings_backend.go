package tui

import (
	"fmt"
	"regexp"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
)

var backendToolName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,127}$`)

type backendToolsState struct {
	selected backendToolRow
	drafts   map[string]string
}

type backendToolRow struct {
	id, tool, identity string
	disabled           bool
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
		row := backendToolRow{id, name, identity, disabled}
		if restore && name == d.backend.selected.tool {
			found = true
			p.selected = len(p.options)
		}
		if hint != "" {
			hint = " · " + hint
		}
		p.options = append(p.options, option{value: "tool/" + name, label: label, detail: detail, hint: identity + hint, data: row})
	}
	for _, name := range inst.Tools {
		disabled := slices.Contains(inst.DisabledTools, name)
		state := m.tr("Not excluded", "未排除")
		if disabled {
			state = m.tr("Disabled", "已禁用")
		}
		hint := line(name)
		if inst.CustomNames {
			hint += m.tr(" · suggested name", " · 建议名称")
		}
		add(name, line(name), state, hint, disabled)
	}
	for _, name := range inst.DisabledTools {
		if !slices.Contains(inst.Tools, name) {
			add(name, line(name), m.tr("Disabled", "已禁用"), line(name)+m.tr(" · remove exclusion", " · 移除排除项"), true)
		}
	}
	if inst.CustomNames {
		add("", m.tr("Disable by name…", "按名称禁用…"), "", m.tr("Suggestions only · enter an exact name", "列表仅供参考 · 输入准确名称"), false)
	}
	if len(p.options) == 0 {
		p.options = []option{{label: m.tr("Read-only", "只读"), hint: identity, data: inst, disabled: true}}
		return
	}
	if !found && inst.CustomNames {
		// Removing a custom exclusion drops its row. Stay on the name prompt, not another tool.
		p.selected = len(p.options) - 1
		found = true
	}
	if !found {
		p.selected = len(p.options)
		p.options = append(p.options, option{disabled: true, label: m.tr("Selection removed", "所选项已移除"), hint: identity})
	}
}
