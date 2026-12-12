package tui

import (
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// requireSession reports a toast when the focused tab has no session yet.
func (m *Model) requireSession() bool {
	if m.sid() == "" {
		m.warn(m.tr("Send a message to create a session first, or choose an existing one", "请先发送一条消息以创建会话，或选择一个已有会话"))
		return false
	}
	return true
}

// ---- model and thinking ----
//
// Choosing happens in the model panel above the footer (footer.go); the
// cycle keys below step through the list without opening it.

// requestModels cycles the model by step. A tab without a running Pi uses
// models.preview and never starts Pi.
func (m *Model) requestModels(step int) tea.Cmd {
	if m.routes {
		return m.cycleRoute(m.cur, step)
	}
	t := m.cur
	if t.meta().ReadOnly {
		return nil
	}
	if t.offline() {
		return m.offlineModels(t, actCycle, step)
	}
	return m.call(request{method: proto.MethodSessionModels, session: t.session, tab: t.id, action: actCycle, step: step}, proto.SessionRef{Session: t.session})
}

func previewModels(pv *proto.ModelsPreviewResult, all bool) []view.ModelInfo {
	list := pv.Models
	if all && len(pv.Available) > 0 {
		list = pv.Available
	}
	var out []view.ModelInfo
	for _, x := range list {
		out = append(out, x.ModelInfo)
	}
	return out
}

func cycleModel(models []view.ModelInfo, current view.ModelInfo, step int) view.ModelInfo {
	key := modelKey(current)
	i := slices.IndexFunc(models, func(x view.ModelInfo) bool { return modelKey(x) == key })
	n := len(models)
	return models[((i+step)%n+n)%n]
}

func modelKey(x view.ModelInfo) string { return x.Provider + "/" + x.ID }

func (m *Model) setModel(session string, x view.ModelInfo) tea.Cmd {
	return m.call(request{method: proto.MethodSessionSetModel, session: session}, proto.SetModelParams{Session: session, Provider: x.Provider, ID: x.ID})
}

// modelsReady cycles through the enabled scope (all models when none is
// configured), like pi-goui's cycle_model.
func (m *Model) modelsReady(r request, v proto.ModelsResult) tea.Cmd {
	models := v.Scoped
	if len(models) == 0 {
		models = v.Models
	}
	if len(models) == 0 {
		return m.warn(m.tr("No models available (log in or configure models with pi on the daemon host)", "没有可用模型（请在 daemon 主机上用 pi 登录或配置模型）"))
	}
	return m.setModel(r.session, cycleModel(models, v.Current, r.step))
}

// requestThinking cycles the thinking level.
func (m *Model) requestThinking() tea.Cmd {
	if m.routes {
		return m.routeLevel(m.cur, actCycle)
	}
	t := m.cur
	if t.meta().ReadOnly {
		return nil
	}
	if t.offline() {
		return m.offlineThinking(t, actCycle)
	}
	return m.call(request{method: proto.MethodSessionThinkingLevels, session: t.session, tab: t.id, action: actCycle}, proto.SessionRef{Session: t.session})
}

func (m *Model) setThinking(session, level string) tea.Cmd {
	return m.call(request{method: proto.MethodSessionSetThinking, session: session}, proto.SetThinkingParams{Session: session, Level: level})
}

func (m *Model) thinkingReady(r request, v proto.ThinkingLevelsResult) tea.Cmd {
	if len(v.Levels) == 0 {
		return m.warn(m.tr("The current model has no thinking levels", "当前模型不支持思考档位"))
	}
	i := slices.Index(v.Levels, v.Current)
	return m.setThinking(r.session, v.Levels[(i+1)%len(v.Levels)])
}

// ---- resume ----

func (m *Model) openResume(all bool) tea.Cmd {
	return m.resumeScope(all, false)
}

func (m *Model) resumeScope(all, hidden bool) tea.Cmd {
	m.popupVersion++
	p := m.findPopup("resume")
	if p == nil {
		p = newPopup(kindList, m.tr("Resume session", "恢复会话"))
		p.tag, p.hasEdit, p.filter = "resume", true, true
		p.edit.Area.Placeholder = m.tr("Filter titles, directories…", "筛选标题、目录…")
		p.extra = resumeKeys
		p.choose = func(m *Model, o option) tea.Cmd {
			s, ok := o.data.(proto.SessionSummary)
			if !ok {
				return nil
			}
			if p.hidden {
				if s.LogicalID == "" || !m.logical {
					return nil
				}
				return m.call(request{method: proto.MethodSessionsRestore, logicalID: s.LogicalID, cwd: s.Cwd}, proto.LogicalRef{LogicalID: s.LogicalID})
			}
			return m.openRecent(recentTarget{logicalID: s.LogicalID, file: s.File, session: s.Session, cwd: s.Cwd})
		}
		m.push(p)
	}
	p.scopeAll, p.hidden, p.version = all, hidden, m.popupVersion
	p.options = []option{{label: m.tr("Loading…", "加载中…"), disabled: true}}
	p.nextPage, p.help = "", ""
	p.subtitle = m.tr("Current project · ", "当前项目 · ") + m.displayPath(m.opts.Cwd) + m.tr("   (Tab for all projects)", "   (Tab 切换到全部项目)")
	cwd := m.opts.Cwd
	if all {
		p.subtitle, cwd = m.tr("All projects   (Tab for the current project)", "全部项目   (Tab 切换到当前项目)"), ""
	}
	if all && m.logical {
		p.subtitle = m.tr("All projects   (Tab for hidden sessions)", "全部项目   (Tab 切换到已隐藏)")
	}
	if hidden {
		p.subtitle = m.tr("Hidden   (Tab for current project)", "已隐藏   (Tab 切换到当前项目)")
	}
	p.resumeCwd = cwd
	return m.resumePage(p, "")
}

func (m *Model) resumePage(p *popup, cursor string) tea.Cmd {
	p.nextPage = "" // only one outstanding page per picker version
	return m.call(request{method: proto.MethodSessionsList, action: actResume, version: p.version, cursor: cursor}, proto.SessionsListParams{Cwd: p.resumeCwd, Hidden: p.hidden, Cursor: cursor, Limit: 500})
}

func (m *Model) refreshResume() tea.Cmd {
	if p := m.findPopup("resume"); p != nil {
		m.popupVersion++
		p.version = m.popupVersion
		return m.resumePage(p, "")
	}
	return nil
}

func resumeKeys(m *Model, p *popup, ch string) (tea.Cmd, bool) {
	o, ok := p.chosen()
	s, isSession := o.data.(proto.SessionSummary)
	tg := summaryTarget(s, s.Session, m.summaryTitle(s))
	switch {
	case m.opts.Keys.Match("tui.input.tab", ch):
		if m.logical && p.scopeAll && !p.hidden {
			return m.resumeScope(true, true), true
		}
		return m.openResume(!p.scopeAll), true
	case ch == "ctrl+l" && p.nextPage != "":
		return m.resumePage(p, p.nextPage), true
	case p.hidden:
		return nil, false
	case ok && isSession && (m.opts.Keys.Match("app.session.rename", ch) || m.opts.Keys.Match("mogu.session.rename", ch)):
		return m.askRename(tg), true
	case ok && isSession && (m.opts.Keys.Match("app.session.delete", ch) || m.opts.Keys.Match("mogu.session.delete", ch)):
		return m.askDelete(tg), true
	}
	return nil, false
}

func summaryText(s proto.SessionSummary) string {
	return sessionTitle(s.Name, s.FirstMessage, s.NativeID, s.LogicalID, s.Session)
}

func sessionTitle(name, caption, nativeID, logicalID, session string) string {
	for _, text := range []string{name, caption} {
		if text != "" && text != "New session" && text != nativeID && text != logicalID && text != session {
			return text
		}
	}
	return ""
}
func (m *Model) summaryTitle(s proto.SessionSummary) string {
	if text := summaryText(s); text != "" {
		return text
	}
	if s.LogicalID == "" && s.File != "" {
		return baseName(s.File)
	}
	return m.tr("Untitled session", "未命名会话")
}

func (m *Model) resumeReady(r request, v proto.SessionsListResult) {
	p := m.findPopup("resume")
	if p == nil || p.version != r.version {
		return
	}
	selected, _ := p.chosen()
	now := time.Now()
	if !p.hidden {
		m.listedVisible(v.Sessions)
	}
	if r.cursor == "" {
		p.options = nil
	}
	p.nextPage = v.Next
	for _, s := range v.Sessions {
		detail := relTime(s.Modified, now)
		if p.scopeAll {
			detail += "  " + m.displayPath(s.Cwd)
		}
		if s.Session != "" {
			detail = "● " + string(s.Status) + "  " + detail
		}
		p.options = append(p.options, option{label: m.summaryTitle(s), detail: detail, value: historyKey(s.LogicalID, s.File), data: s})
	}
	if len(p.options) == 0 {
		p.options = []option{{label: m.tr("No past sessions", "没有历史会话"), disabled: true}}
	}
	p.help = m.tr("Enter open · Tab scope · F2/Ctrl+R rename · Del/Ctrl+D delete · Esc close", "Enter 打开 · Tab 范围 · F2/Ctrl+R 重命名 · Del/Ctrl+D 删除 · Esc 关闭")
	if p.hidden {
		p.help = m.tr("Enter restore and open · Tab scope · Esc close", "Enter 恢复并打开 · Tab 范围 · Esc 关闭")
	}
	if p.nextPage != "" {
		p.help = m.tr("Ctrl+L load more · ", "Ctrl+L 加载更多 · ") + p.help
	}
	if selected.value != "" {
		p.selectValue(selected.value)
	}
	p.moveTo(m, p.selected)
}

// ---- help ----

func (m *Model) openHelp() tea.Cmd {
	p := newPopup(kindText, m.tr("Key bindings and commands", "快捷键与命令"))
	p.tag = "help"
	p.message = m.helpText()
	m.push(p)
	return nil
}
