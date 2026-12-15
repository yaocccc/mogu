package tui

import (
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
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

// The cycle keys share the same live/offline boundary. A cold tab uses
// models.preview and never acquires a writer just to choose a setting.
func (m *Model) cycleSetting(method string, step int) tea.Cmd {
	t := m.cur
	if m.routes {
		if method == proto.MethodSessionThinkingLevels {
			return m.routeLevel(t, actCycle)
		}
		return m.cycleRoute(t, step)
	}
	if t.meta().ReadOnly {
		return nil
	}
	if t.offline() {
		return m.cyclePreview(t, method, step)
	}
	return m.call(request{method: method, session: t.session, tab: t.id, action: actCycle, step: step}, proto.SessionRef{Session: t.session})
}

func previewModels(pv *proto.ModelsPreviewResult, all bool) []view.ModelInfo {
	list := render.Variant(all && len(pv.Available) > 0, pv.Available, pv.Models)
	out := slices.Grow([]view.ModelInfo(nil), len(list))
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

func (m *Model) noModelsHint() string {
	return m.tr("No usable models · run mogud doctor on the daemon host to check Pi or Codex", "没有可用模型 · 请在 daemon 主机上运行 mogud doctor 检查 Pi 或 Codex")
}

func modelKey(x view.ModelInfo) string { return x.Provider + "/" + x.ID }

// modelsReady cycles through the enabled scope (all models when none is
// configured), like pi-goui's cycle_model.
func (m *Model) modelsReady(r request, v proto.ModelsResult) tea.Cmd {
	models := render.Variant(len(v.Scoped) > 0, v.Scoped, v.Models)
	if len(models) == 0 {
		return m.warn(m.noModelsHint())
	}
	x := cycleModel(models, v.Current, r.step)
	return m.call(request{method: proto.MethodSessionSetModel, session: r.session}, proto.SetModelParams{Session: r.session, Provider: x.Provider, ID: x.ID})
}

func (m *Model) setThinking(session, level string) tea.Cmd {
	return m.call(request{method: proto.MethodSessionSetThinking, session: session}, proto.SetThinkingParams{Session: session, Level: level})
}

func nextThinking(levels []string, current string) string {
	return levels[(slices.Index(levels, current)+1)%len(levels)]
}

func (m *Model) thinkingReady(r request, v proto.ThinkingLevelsResult) tea.Cmd {
	if len(v.Levels) == 0 {
		return m.warn(m.tr("The current model has no thinking levels", "当前模型不支持思考档位"))
	}
	return m.setThinking(r.session, nextThinking(v.Levels, v.Current))
}

// ---- resume ----

func (p *popup) rememberSource(id string) {
	if id != "" && id != "mixed" && !slices.Contains(p.resumeSources, id) {
		p.resumeSources = append(p.resumeSources, id)
	}
}

func (m *Model) openResume(all bool) tea.Cmd {
	return m.inWorkspace(true, func() tea.Cmd { return m.resumeScope(all, false) })
}

func (m *Model) resumeScope(all, hidden bool) tea.Cmd {
	return m.showResume(all, hidden, "")
}

func (m *Model) showResume(all, hidden bool, backend string) tea.Cmd {
	m.popupVersion++
	p := m.findPopup("resume")
	if p == nil {
		p = newPopup(kindList, m.tr("Resume session", "恢复会话"))
		p.tag, p.hasEdit, p.filter = "resume", true, true
		p.edit.Area.Placeholder = m.tr("Search titles or directories…", "按标题或目录搜索…")
		p.extra, p.change = resumeKeys, resumeEdited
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
	p.resumeBackend, p.resumeRestart = backend, false
	p.resumePages, p.resumeDirty = nil, false
	p.rememberSource(backend)
	p.options = []option{{label: m.tr("Loading…", "加载中…"), disabled: true}}
	p.nextPage = ""
	p.help = m.resumeHint(p)
	p.resumeCwd = render.Variant(all, "", m.opts.Cwd)
	return m.resumePage(p, "")
}

func (m *Model) resumePage(p *popup, cursor string) tea.Cmd {
	if cursor == "" {
		p.resumeScanned = nil
	}
	q := proto.SessionsListParams{Cwd: p.resumeCwd, Hidden: p.hidden, Cursor: cursor, Limit: sessionPageSize, Indexed: m.logical}
	if m.logical && !p.resumeLegacy {
		q.Query, q.Source = strings.TrimSpace(p.edit.Value()), p.resumeBackend
	}
	p.resumeBusy = true
	return m.call(request{method: proto.MethodSessionsList, action: actResume, version: p.version, cursor: cursor}, q)
}

func (m *Model) refreshResume() tea.Cmd {
	if p := m.findPopup("resume"); p != nil {
		m.popupVersion++
		p.version = m.popupVersion
		p.resumePages, p.nextPage, p.resumeDirty = nil, "", false
		return m.resumePage(p, "")
	}
	return nil
}

func (m *Model) resumeFilters(p *popup) []pickerFilter {
	filters := []pickerFilter{{"project", m.tr("Current project", "当前项目")}, {"all", m.tr("All projects", "全部项目")}}
	if !m.logical {
		return filters
	}
	filters = append(filters, pickerFilter{"archived", m.tr("Archived", "已归档")})
	var routes []proto.ModelRoute
	if m.cur != nil {
		routes = m.routeRows(m.cur)
	}
	if pv := m.previews[m.opts.Cwd]; len(routes) == 0 && pv != nil {
		routes = pv.Routes
	}
	var backends []pickerFilter
	for _, b := range backendChoices(routes, p.resumeSources) {
		if b.id != "mixed" {
			backends = append(backends, pickerFilter{"backend:" + b.id, b.label})
		}
	}
	// One instance needs no filter; a selected one stays reachable.
	if len(backends) < 2 && p.resumeBackend == "" {
		return filters
	}
	return append(filters, backends...)
}

func (m *Model) resumeTabs(p *popup, width int) []filterTab {
	filters, active := m.resumeFilters(p), p.resumeFilter()
	const backendStart = 3 // Current project, All projects, Archived
	tabs := groupedTabs(filters, active, width, backendStart)
	if len(tabs) == len(filters) {
		return tabs
	}
	filters[0].label, filters[1].label = m.tr("Project", "当前"), m.tr("All", "全部")
	tabs = groupedTabs(filters, active, width, backendStart)
	if len(tabs) == len(filters) {
		return tabs
	}

	// A clipped tab must not strand mouse users. Each arrow selects the
	// adjacent hidden scope, with the same hit testing as an ordinary tab.
	tabs = groupedTabs(filters, active, width-4, backendStart)
	first, last := active, active
	if len(tabs) > 0 {
		first, last = tabs[0].id, tabs[len(tabs)-1].id
	}
	if first != filters[0].id {
		for i := range tabs {
			tabs[i].x += 2
		}
		prev := filterTab{pickerFilter{nextFilter(filters, first, -1), "‹"}, 0, 1}
		tabs = append([]filterTab{prev}, tabs...)
	}
	if last != filters[len(filters)-1].id {
		x := 0
		if len(tabs) > 0 {
			end := tabs[len(tabs)-1]
			x = end.x + end.width + 1
		}
		tabs = append(tabs, filterTab{pickerFilter{nextFilter(filters, last, 1), "›"}, x, 1})
	}
	return tabs
}

func (p *popup) resumeFilter() string {
	if p.resumeBackend != "" {
		return "backend:" + p.resumeBackend
	}
	if p.hidden {
		return "archived"
	}
	return render.Variant(p.scopeAll, "all", "project")
}

func (m *Model) selectResumeFilter(p *popup, id string) tea.Cmd {
	if id == p.resumeFilter() || (!m.logical && id != "project" && id != "all") {
		return nil
	}
	if backend, ok := strings.CutPrefix(id, "backend:"); ok {
		return m.showResume(true, false, backend)
	}
	return m.resumeScope(id != "project", id == "archived")
}

// Unlike choosing a row, these actions leave the picker open.
const actArchivedEdit = "archived-edit"

func (m *Model) editArchived(o option, remove bool) tea.Cmd {
	s, ok := o.data.(proto.SessionSummary)
	if !m.logical || !ok || o.disabled || s.LogicalID == "" {
		return nil
	}
	if remove {
		tg := summaryTarget(s, s.Session, m.summaryTitle(s))
		tg.archived = true
		return m.askDelete(tg)
	}
	return m.call(request{method: proto.MethodSessionsRestore, logicalID: s.LogicalID, action: actArchivedEdit}, proto.LogicalRef{LogicalID: s.LogicalID})
}

func resumeKeys(m *Model, p *popup, ch string) (tea.Cmd, bool) {
	o, ok := p.chosen()
	s, isSession := o.data.(proto.SessionSummary)
	tg := summaryTarget(s, s.Session, m.summaryTitle(s))
	remove := m.opts.Keys.Match("app.session.delete", ch) || m.opts.Keys.Match("mogu.session.delete", ch)
	match := m.opts.Keys.Matcher(ch)
	// While more pages exist, moving down stops at the last loaded row
	// instead of wrapping, and fetches the next page near the end.
	if down := max(selectionStep(match), pageDelta(match, m.lay.popup.rows-1)); down > 0 && p.nextPage != "" {
		p.moveTo(m, p.selected+down)
		return m.resumeScrolled(p, down), true
	}
	switch {
	case ch == "tab" || ch == "shift+tab" || m.opts.Keys.Match("tui.input.tab", ch):
		dir := render.Variant(ch == "shift+tab", -1, 1)
		return m.selectResumeFilter(p, nextFilter(m.resumeFilters(p), p.resumeFilter(), dir)), true
	case p.hidden && (ch == "ctrl+r" || remove):
		return m.editArchived(o, ch != "ctrl+r"), true
	case p.hidden:
		return nil, false
	case ok && isSession && (m.opts.Keys.Match("app.session.rename", ch) || m.opts.Keys.Match("mogu.session.rename", ch)):
		return m.askRename(tg), true
	case ok && isSession && remove:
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

func (m *Model) resumeReady(r request, v proto.SessionsListResult) tea.Cmd {
	p := m.findPopup("resume")
	if p == nil || p.version != r.version {
		return nil
	}
	p.resumeBusy = false
	selected, _ := p.chosen()
	now := time.Now()
	if !p.hidden {
		m.listedVisible(v.Sessions)
	}
	if m.logical {
		for _, status := range v.Discovery {
			p.rememberSource(status.Instance)
		}
	}
	// Missing total is a legacy reply. An inconsistent zero must not
	// disable local filtering or make old backend scopes unreachable.
	p.resumeLegacy = p.resumeLegacy || !m.logical || v.Total < 0 || (v.Total == 0 && (len(v.Sessions) != 0 || v.Next != ""))
	p.filter = p.resumeLegacy
	if v.TitlesPending && !p.resumeLegacy {
		for _, page := range p.resumePages {
			if page.cursor != r.cursor || page.start+len(v.Sessions) > len(p.options) {
				continue
			}
			for i := range v.Sessions {
				if old, ok := p.options[page.start+i].data.(proto.SessionSummary); ok {
					retainPageTitle(&v.Sessions[i], old)
				}
			}
			break
		}
	}
	page := make([]option, 0, len(v.Sessions))
	viewing := ""
	if m.cur != nil {
		viewing = historyKey(m.cur.logicalID, m.cur.file)
	}
	for _, s := range v.Sessions {
		if m.logical {
			p.rememberSource(s.Source)
		}
		if p.resumeBackend != "" && s.Source != p.resumeBackend {
			continue
		}
		var detail string
		if p.scopeAll {
			detail = m.displayPath(s.Cwd)
		}
		key := historyKey(s.LogicalID, s.File)
		page = append(page, option{label: m.summaryTitle(s), detail: detail, meta: relTime(s.Modified, now), value: key, data: s, current: key != "" && key == viewing})
	}
	if len(p.options) == 1 && p.options[0].disabled {
		p.options = nil
	}
	previous := -1
	if p.resumeLegacy {
		if r.cursor == "" {
			p.options = nil
		}
		p.options = append(p.options, page...)
		p.nextPage = v.Next
	} else {
		previous = p.mergeResumePage(r.cursor, v, page)
	}
	// Older daemons page across all instances. Skip pages with no rows for
	// this backend, retaining only matches. Bound each burst; scrolling continues.
	if p.resumeLegacy && p.resumeBackend != "" && p.nextPage != "" {
		switch {
		case p.nextPage == r.cursor || slices.Contains(p.resumeScanned, p.nextPage):
			p.nextPage = ""
			msg := m.tr("Repeated history cursor", "历史分页游标重复")
			if len(p.options) == 0 {
				p.options = []option{{label: msg, disabled: true}}
			}
			m.warn(msg)
		case len(page) == 0 && len(p.resumeScanned) < 16:
			p.resumeScanned = append(p.resumeScanned, p.nextPage)
			if len(p.options) == 0 {
				p.options = []option{{label: m.tr("Loading…", "加载中…"), disabled: true}}
			}
			return m.resumePage(p, p.nextPage)
		}
	}
	p.resumeRestart = false
	if len(p.options) == 0 {
		empty := m.tr("No past sessions", "没有历史会话")
		if !p.resumeLegacy && strings.TrimSpace(p.edit.Value()) != "" {
			empty = m.tr("No matches", "无匹配项")
			if v.TitlesPending {
				empty = m.tr("Searching…", "搜索中…")
			}
		} else if v.TitlesPending {
			empty = m.tr("Loading…", "加载中…")
		} else if p.resumeBackend != "" && p.nextPage != "" {
			empty = m.tr("Scroll down to search more history", "向下滚动继续查找历史会话")
		} else if p.hidden {
			empty = m.tr("No archived sessions", "暂无已归档会话")
		}
		p.options = []option{{label: empty, disabled: true}}
	}
	p.help = m.resumeHint(p)
	if selected.value != "" {
		p.selectValue(selected.value)
	}
	p.moveTo(m, p.selected)
	if previous >= 0 {
		return m.resumePage(p, p.resumePages[previous].cursor)
	}
	return m.refreshChangedResume()
}

// ---- help ----

func (m *Model) openHelp() tea.Cmd {
	p := newPopup(kindText, m.tr("Key bindings and commands", "快捷键与命令"))
	p.tag = "help"
	p.message = m.helpText()
	m.push(p)
	return nil
}
