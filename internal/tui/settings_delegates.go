package tui

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/input"
	"github.com/yaocccc/mogu/internal/tui/render"
)

var delegateName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

// The editor owns its original snapshot. Invalidation can replace the list
// underneath it, never the precondition for a rename, edit or deletion.
type delegateDraft struct {
	before *proto.DelegateProfile
	after  proto.DelegateProfile
	routes []*proto.ModelRoute
	byName map[[2]string]*proto.ModelRoute // backend + spelling; nil for ambiguous or unavailable
	cwd    string
	host   string
	status string

	// Each field keeps its own caret, viewport and undo history across
	// focus changes and asynchronous catalog/model refreshes.
	name, description input.Editor
	invalid           string
	saving            bool
}

func delegateModel(r proto.ModelRoute) string {
	if r.Provider == "" {
		return r.Model
	}
	return r.Provider + "/" + r.Model
}

// Like delegateRoute, count both spellings, even for unavailable routes.
// Picker identity is the row in this preview, not a joined provider/model.
func (e *delegateDraft) setRoutes(rows []proto.ModelRoute) {
	e.routes = nil
	e.byName = make(map[[2]string]*proto.ModelRoute)
	for i := range rows {
		r := &rows[i]
		if r.BackendID == "" || r.Model == "" {
			continue
		}
		if r.Available {
			e.routes = append(e.routes, r)
		}
		add := func(model string) {
			key := [2]string{r.BackendID, model}
			if _, exists := e.byName[key]; exists || !r.Available {
				e.byName[key] = nil
			} else {
				e.byName[key] = r
			}
		}
		add(r.Model)
		if r.Provider != "" {
			add(delegateModel(*r))
		}
	}
}

func (e *delegateDraft) route() (proto.ModelRoute, bool) {
	r := e.byName[[2]string{e.after.Backend, e.after.Model}]
	if r == nil {
		return proto.ModelRoute{}, false
	}
	return *r, true
}

// Model discovery belongs to the draft, not the settings write slot. A slow
// backend must not block editing text or deleting an obsolete profile.
func (m *Model) loadDelegateModels(p *popup, d *daemonSettingsPage) tea.Cmd {
	e := d.delegate
	e.status = ""
	m.delegateFields(p, d)
	return m.call(request{method: proto.MethodModelsPreview, delegate: e}, proto.ModelsPreviewParams{Cwd: e.cwd})
}

func (m *Model) delegatePreview(e *delegateDraft, msg client.Message) {
	p := m.findPopup("setting")
	if p == nil {
		return
	}
	d, ok := p.stash.(*daemonSettingsPage)
	if !ok || d.delegate != e {
		return
	}
	v, err := decode[proto.ModelsPreviewResult](msg.Result)
	if msg.Error != nil || err != nil {
		e.status = m.tr("Model list failed · select Model to retry", "模型加载失败 · 选择模型重试")
	} else {
		e.setRoutes(v.Routes)
		if len(e.routes) == 0 {
			e.status = m.tr("mogud doctor · no models · select Model to retry", "mogud doctor · 无可用模型 · 选择模型重试")
		}
	}
	m.delegateFields(p, d)
}

func (m *Model) showDelegateList(p *popup, d *daemonSettingsPage, msg client.Message, updated bool) {
	v, err := decode[proto.DelegateList](msg.Result)
	list := cmp.Or(d.list, p)
	if msg.Error != nil || err != nil || v.Profiles == nil {
		status := m.tr("Load failed · F5 retry", "获取失败 · F5 重试")
		if updated {
			status = m.tr("Change unconfirmed · F5 refresh", "更改未确认 · F5 刷新")
		}
		list.options, list.selected = []option{{value: "refresh", label: status}}, 0
	} else {
		selected, _ := list.chosen()
		if e := d.delegate; e != nil {
			selected.value = "add"
			if e.before != nil {
				selected.value = "profile/" + e.before.Name
			}
		}
		if updated && d.delegate != nil {
			selected.value = "profile/" + d.delegate.after.Name
			p.title, d.list, d.delegate = list.title, nil, nil
			list = p
		}
		list.options, list.selected = nil, 0
		for _, profile := range v.Profiles {
			list.options = append(list.options, option{value: "profile/" + profile.Name, data: profile,
				label: line(profile.Name), detail: line(profile.Backend + " · " + profile.Model), hint: line(profile.Description)})
		}
		add := option{value: "add", label: m.tr("+ Add profile", "+ 添加配置")}
		if len(v.Profiles) == 0 {
			add.hint = m.tr("No profiles yet. Choose a model and describe when to delegate to it.", "暂无子会话配置。请选择模型并说明何时派发任务。")
		}
		list.options = append(list.options, add)
		list.selectValue(selected.value)
	}
}

func (m *Model) delegateRows(v proto.DelegateProfile) []option {
	model := m.tr("Choose a model", "选择模型")
	if v.Model != "" {
		model = line(v.Backend + " · " + v.Model)
	}
	return []option{
		{value: "name", label: m.tr("Name", "名称"), detail: line(v.Name)},
		{value: "description", label: m.tr("Description", "描述"), detail: v.Description},
		{value: "model", label: m.tr("Model", "模型"), detail: model},
		{value: "thinking", label: m.tr("Thinking", "思考档位"), detail: cmp.Or(line(v.Thinking), m.tr("Default", "默认"))},
	}
}

func (m *Model) delegateFields(p *popup, d *daemonSettingsPage) {
	e := d.delegate
	v := e.after
	route, available := e.route()
	status := e.status
	loading := len(e.routes) == 0 && status == ""
	stale := e.before != nil && !slices.ContainsFunc(d.list.options, func(o option) bool { return o.data == *e.before })
	if d.list.options[0].value == "refresh" {
		status, stale = d.list.options[0].label, true
	} else if stale {
		status = m.tr("Profile changed · go back and reopen it", "配置已更改 · 请返回后重新打开")
	} else if loading {
		status = m.tr("Loading models…", "正在加载模型…")
	} else if status == "" && !available && v.Model != "" {
		status = m.tr("Select a model from the list", "请从列表中重新选择模型")
	}
	p.options = m.delegateRows(v)
	p.options = append(p.options, option{value: "save", label: m.tr("Save", "保存"), disabled: loading || stale})
	if e.before != nil {
		p.options = append(p.options, option{value: "delete", label: m.tr("Delete", "删除"), disabled: stale})
	}
	for i := range p.options {
		o := &p.options[i]
		switch o.value {
		case "model":
			o.disabled = loading
		case "thinking":
			o.disabled = loading || len(route.Thinking) == 0 && v.Thinking == ""
		}
		o.hint = status
	}
}

func (p *popup) delegateInput() *input.Editor {
	d, ok := p.stash.(*daemonSettingsPage)
	if !ok || d.delegate == nil {
		return nil
	}
	switch p.options[p.selected].value {
	case "name":
		return &d.delegate.name
	case "description":
		return &d.delegate.description
	}
	return nil
}

// Keep the draft current on every change. Navigation, including a click
// directly on Save, never needs to submit or close a separate field popup.
func (m *Model) editDelegate(p *popup, field *input.Editor, action string, msg tea.Msg) tea.Cmd {
	e := p.stash.(*daemonSettingsPage).delegate
	// A narrow frame can hide the daemon label. That blocks remote writes,
	// not local typing in an existing draft for the same host.
	if e.saving || e.host != m.settingsHost() {
		return nil
	}
	if g := m.lay.popup; g.active && (g.w < 30 || g.h < 9) {
		return nil
	}
	if paste, ok := msg.(tea.PasteMsg); ok && field == &e.name && strings.ContainsRune(paste.Content, '\n') {
		return m.warn(m.tr("Name must be one line", "名称只能有一行"))
	}
	before := field.Value()
	cmd := field.Update(action, msg)
	if value := field.Value(); value != before {
		if field == &e.name {
			e.after.Name = value
		} else {
			e.after.Description = value
		}
		p.options[p.selected].detail = value
		e.invalid = ""
	}
	return cmd
}

func (m *Model) delegateInputKey(p *popup, field *input.Editor, k tea.KeyPressMsg, ch string) tea.Cmd {
	if fieldTextChord(ch) {
		return m.editDelegate(p, field, "", k)
	}
	e := p.stash.(*daemonSettingsPage).delegate
	multi := field == &e.description
	match := m.opts.Keys.Matcher(ch)
	step := selectionStep(match)
	if step == 0 && (ch == "up" || ch == "down") {
		step = render.Variant(ch == "up", -1, 1)
	}
	action := m.opts.Keys.EditorAction(ch, multi)
	switch {
	case ch == "escape" || match("tui.select.cancel"):
		return m.backSettings(p, nil)
	case multi && ch != "ctrl+s" && (ch == "enter" || match("tui.input.submit") || match("tui.input.newLine")):
		action = "tui.input.newLine"
	case ch == "enter" || ch == "ctrl+s" || match("tui.input.submit") || match("tui.select.confirm"):
		if !multi && !delegateName.MatchString(e.after.Name) || multi && strings.TrimSpace(e.after.Description) == "" {
			e.invalid = p.options[p.selected].value
			return nil
		}
		p.moveTo(m, p.selected+1)
		return nil
	case step != 0:
		// Move through wrapped lines before leaving the description.
		a := &field.Area
		line := a.LineInfo()
		first := a.Line() == 0 && line.RowOffset == 0
		last := a.Line() == a.LineCount()-1 && line.RowOffset == line.Height-1
		if !multi || step < 0 && first || step > 0 && last {
			p.moveTo(m, (p.selected+step+len(p.options))%len(p.options))
			return nil
		}
		action = render.Variant(step < 0, "tui.editor.cursorUp", "tui.editor.cursorDown")
	case pageDelta(match, 1) != 0:
		p.moveTo(m, p.selected+pageDelta(match, m.lay.popup.rows-1))
		return nil
	}
	return m.editDelegate(p, field, action, k)
}

func (m *Model) chooseDelegate(p *popup, d *daemonSettingsPage, o option) tea.Cmd {
	if d.target == "" || d.target != m.settingsHost() {
		return nil
	}
	e := d.delegate
	if e == nil {
		e = &delegateDraft{host: d.target, cwd: m.info.DefaultCwd}
		if m.cur != nil && m.cur.cwd != "" {
			e.cwd = m.cur.cwd
		}
		if v, ok := o.data.(proto.DelegateProfile); ok {
			e.before, e.after = &v, v
		}
		e.name, e.description = m.newFieldEditor(), m.newFieldEditor()
		e.name.Area.Focus()
		e.description.Area.Focus()
		e.name.Area.Placeholder = m.tr("Start with a letter or digit", "以英文字母或数字开头")
		e.description.Area.Placeholder = m.tr("When should this subagent be used?", "何时使用此子会话？")
		e.name.SetValue(render.Clean(e.after.Name))
		e.description.SetValue(render.Clean(e.after.Description))
		d.delegate = e
		d.list = &popup{title: p.title, options: p.options, selected: p.selected, top: p.top}
		p.selected, p.top = 0, 0
		return m.loadDelegateModels(p, d)
	}
	if e.host != d.target {
		return m.warn(m.tr("Daemon changed · reopen settings", "daemon 已更改 · 请重新打开设置"))
	}
	v := &e.after
	switch o.value {
	case "model", "thinking":
		if o.value == "model" && len(e.routes) == 0 {
			return m.loadDelegateModels(p, d)
		}
		m.delegateChoices(p, d, o)
	case "save":
		r, ok := e.route()
		switch {
		case !delegateName.MatchString(v.Name):
			p.selectValue("name")
			return m.warn(m.tr("Enter a valid name", "请填写有效名称"))
		case slices.ContainsFunc(d.list.options, func(o option) bool {
			other, ok := o.data.(proto.DelegateProfile)
			return ok && (e.before == nil || other.Name != e.before.Name) && strings.EqualFold(other.Name, v.Name)
		}):
			p.selectValue("name")
			return m.warn(m.tr("Name already in use", "名称已被使用"))
		case strings.TrimSpace(v.Description) == "":
			p.selectValue("description")
			return m.warn(m.tr("Description required", "请填写描述"))
		case !ok:
			p.selectValue("model")
			return m.warn(m.tr("Choose an available model", "请选择可用模型"))
		case v.Thinking != "" && !slices.Contains(r.Thinking, v.Thinking):
			p.selectValue("thinking")
			return m.warn(m.tr("Choose a supported thinking level", "请选择支持的思考档位"))
		}
		after := *v
		after.Description = strings.TrimSpace(after.Description)
		return m.daemonSettingsCall(p, d, proto.MethodDelegatesUpdate, proto.DelegatesUpdateParams{Before: e.before, After: &after, Cwd: e.cwd})
	case "delete":
		version := p.version
		m.confirmRemoval("delegate-delete", m.tr("Delete subagent profile?", "删除子会话配置？"), line(e.before.Name)+" · "+e.host, func(m *Model) tea.Cmd {
			if p.stash != d || p.version != version || d.delegate != e || m.top() != p {
				return nil
			}
			return m.daemonSettingsCall(p, d, proto.MethodDelegatesUpdate, proto.DelegatesUpdateParams{Before: e.before})
		})
	}
	return nil
}

func (m *Model) delegateChoices(p *popup, d *daemonSettingsPage, field option) {
	e := d.delegate
	v := &e.after
	current := e.byName[[2]string{v.Backend, v.Model}]
	picker := newPopup(kindList, field.label)
	if field.value == "model" {
		picker.hasEdit, picker.filter = true, true
		picker.edit.Area.Placeholder = m.tr("Filter by backend or model…", "筛选后端或模型…")
		labels := make(map[string]bool, len(e.routes))
		for _, route := range e.routes {
			if route == current {
				picker.selected = len(picker.options)
			}
			name := backendName(*route)
			if name == line(route.BackendID) {
				name = ""
			}
			model := delegateModel(*route)
			label := line(route.BackendID + " · " + model)
			if e.byName[[2]string{route.BackendID, model}] != route {
				model = route.Model
			}
			if b := e.before; b != nil && e.byName[[2]string{b.Backend, b.Model}] == route {
				model = b.Model
			}
			labels[label] = true
			picker.options = append(picker.options, option{
				label: label, detail: name, data: route, value: model,
				disabled: e.byName[[2]string{route.BackendID, model}] != route,
			})
		}
		// IDs may contain any separator. Check the displayed text, not just the raw IDs.
		if len(labels) != len(e.routes) {
			for i, r := range e.routes {
				label := fmt.Sprintf("%d. %s · %s", i+1, r.BackendID, r.Model)
				if r.Provider != "" {
					label += " (" + r.Provider + ")"
				}
				picker.options[i].label = line(label)
			}
		}
		picker.move = func(m *Model, p *popup) {
			o, _ := p.chosen()
			p.message = o.label // wrap the selected route above the clipped rows
			if o.disabled {
				p.message += "\n" + m.tr("Ambiguous ID · choose another model", "标识不唯一 · 请选择其他模型")
			}
		}
		picker.move(m, picker)
	} else {
		picker.options = []option{{label: m.tr("Default", "默认")}}
		if current != nil {
			for _, level := range current.Thinking {
				picker.options = append(picker.options, option{label: line(level), value: level})
			}
		}
		picker.selectValue(v.Thinking)
	}
	picker.choose = func(m *Model, o option) tea.Cmd {
		if route, ok := o.data.(*proto.ModelRoute); ok {
			if route != current && !slices.Contains(route.Thinking, v.Thinking) {
				v.Thinking = ""
			}
			v.Backend, v.Model = route.BackendID, o.value
		} else {
			v.Thinking = o.value
		}
		m.delegateFields(p, d)
		return nil
	}
	m.push(picker)
}
