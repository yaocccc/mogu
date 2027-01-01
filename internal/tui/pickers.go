package tui

import (
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// requireSession reports a toast when the focused tab has no session yet.
func (m *Model) requireSession() bool {
	if m.sid() == "" {
		m.warn(m.tr("Send a message to create a session first, or choose an existing one", "请先发送一条消息以创建会话，或选择一个已有会话"))
		return false
	}
	return true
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
		p.tag, p.hasEdit = "resume", true
		p.edit.Area.Placeholder = m.tr("Search titles or directories…", "按标题或目录搜索…")
		p.extra, p.change = resumeKeys, resumeEdited
		p.choose = func(m *Model, o option) tea.Cmd {
			s, ok := o.data.(proto.SessionSummary)
			if !ok {
				return nil
			}
			if p.hidden {
				if s.LogicalID == "" {
					return nil
				}
				return m.call(request{method: proto.MethodSessionsRestore, logicalID: s.LogicalID, cwd: s.Cwd}, proto.LogicalRef{LogicalID: s.LogicalID})
			}
			return m.openRecent(recentTarget{logicalID: s.LogicalID, delegatedBy: s.DelegatedBy, file: s.File, session: s.Session, cwd: s.Cwd, source: sessionOwnerBackend(s.Source, "")})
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
	q := proto.SessionsListParams{ProjectCwd: p.resumeCwd, Hidden: p.hidden, Cursor: cursor, Limit: sessionPageSize, Indexed: true}
	q.Query, q.Source = strings.TrimSpace(p.edit.Value()), p.resumeBackend
	p.resumeBusy, p.resumeDirty, p.resumeCheck = true, false, nil
	return m.call(request{method: proto.MethodSessionsList, action: actResume, version: p.version, cursor: cursor, listID: m.nextListID()}, q)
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
	return scrollingTabs(filters, active, width, backendStart)
}

func scrollingTabs(filters []pickerFilter, active string, width, split int) []filterTab {
	tabs := groupedTabs(filters, active, width, split)
	if len(tabs) == len(filters) {
		return tabs
	}

	// A clipped tab must not strand mouse users. Each arrow selects the
	// adjacent hidden scope, with the same hit testing as an ordinary tab.
	tabs = groupedTabs(filters, active, width-4, split)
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
	if id == p.resumeFilter() {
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
	if !ok || o.disabled || s.LogicalID == "" {
		return nil
	}
	if remove {
		tg := summaryTarget(s, s.Session, summaryTitle(s, m.opts.Theme.Language))
		tg.archived = true
		return m.askDelete(tg)
	}
	return m.call(request{method: proto.MethodSessionsRestore, logicalID: s.LogicalID, action: actArchivedEdit}, proto.LogicalRef{LogicalID: s.LogicalID})
}

func resumeKeys(m *Model, p *popup, ch string) (tea.Cmd, bool) {
	o, ok := p.chosen()
	s, isSession := o.data.(proto.SessionSummary)
	tg := summaryTarget(s, s.Session, summaryTitle(s, m.opts.Theme.Language))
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
	return line(s.Title)
}

func summaryTitle(s proto.SessionSummary, lang i18n.Language) string {
	if text := summaryText(s); text != "" {
		return text
	}
	if s.LogicalID == "" && s.File != "" {
		return baseName(s.File)
	}
	return lang.Text("Untitled session", "未命名会话")
}

func (m *Model) resumeReady(r request, v proto.SessionsListResult) tea.Cmd {
	p := m.findPopup("resume")
	if p == nil || p.version != r.version {
		return nil
	}
	// Change hints cover every project. Recheck this cursor once, but
	// don't make progress depend on the whole daemon going quiet.
	if p.resumeDirty && p.resumeCheck == nil {
		return m.recheckResume(p, r.cursor)
	}
	p.resumeBusy = false
	selected, _ := p.chosen()
	now := time.Now()
	if !p.hidden {
		// Only a fresh page can supply titles or confirm a restore.
		if !p.resumeDirty {
			m.updateSideChoices(func() {
				m.listedPage(v, r.listID)
				m.hydrateTitles(m.summaries, v.Sessions)
			})
		}
		// Don't wait for the title of an already archived row.
		if hidden := m.resumeHiddenIDs(); len(hidden) > 0 {
			v.Sessions = slices.DeleteFunc(v.Sessions, func(row proto.SessionSummary) bool { return hidden[row.LogicalID] })
			if p.resumeDirty {
				// A new history head can release a retired writer's hide
				// before we compare it with the displayed options.
				for id := range hidden {
					if m.visibility(id) == parentUnverified {
						delete(hidden, id)
					}
				}
				p.resumeCheck.omitted = hidden
			}
		}
	}
	for _, status := range v.Discovery {
		p.rememberSource(status.Instance)
	}
	if v.TitlesPending {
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
		p.rememberSource(s.Source)
		if p.resumeBackend != "" && s.Source != p.resumeBackend {
			continue
		}
		detail := render.Variant(p.scopeAll, m.displayPath(s.Cwd), checkoutLabel(p.resumeCwd, s.Cwd))
		key := historyKey(s.LogicalID, s.File)
		page = append(page, option{label: summaryTitle(s, m.opts.Theme.Language), short: m.daemonScope.backendShort(s.Source), detail: detail, meta: relTime(s.Modified, now), value: key, data: s, current: key != "" && key == viewing})
	}
	if len(p.options) == 1 && p.options[0].disabled {
		p.options = nil
	}
	previous := p.mergeResumePage(r.cursor, v, page)
	p.resumeRestart = false
	m.showResumeOptions(p, selected.value)
	if p.resumeDirty {
		return m.finishResumeCheck(p)
	}
	p.resumeCheck = nil
	if previous >= 0 {
		return m.resumePage(p, p.resumePages[previous].cursor)
	}
	return nil
}

func (m *Model) showResumeOptions(p *popup, selected string) {
	if len(p.options) == 0 {
		pending := slices.ContainsFunc(p.resumePages, func(page sessionPage) bool { return page.pending })
		empty := m.tr("No past sessions", "没有历史会话")
		if strings.TrimSpace(p.edit.Value()) != "" {
			empty = render.Variant(pending, m.tr("Searching…", "搜索中…"), m.tr("No matches", "无匹配项"))
		} else if pending {
			empty = m.tr("Loading…", "加载中…")
		} else if p.hidden {
			empty = m.tr("No archived sessions", "暂无已归档会话")
		}
		p.options = []option{{label: empty, disabled: true}}
	}
	p.help = m.resumeHint(p)
	if selected != "" {
		p.selectValue(selected)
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
