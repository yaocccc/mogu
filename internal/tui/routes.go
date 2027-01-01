package tui

import (
	"cmp"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func (m *Model) routeRows(t *tab) []proto.ModelRoute {
	return filterSessionRoutes(t, m.catalogRows(t))
}

func (m *Model) catalogRows(t *tab) []proto.ModelRoute {
	if t.session != "" && t.footer.modelsFor == t.session {
		return t.footer.models.Routes
	}
	if pv := m.previews[t.cwd]; pv != nil {
		return pv.Routes
	}
	return nil
}
func (m *Model) routeCatalogReady(t *tab) bool {
	return (t.session != "" && t.footer.modelsFor == t.session) || m.previews[t.cwd] != nil
}

func (m *Model) hasUsableRoutes(t *tab) bool {
	return slices.ContainsFunc(m.routeRows(t), func(r proto.ModelRoute) bool { return r.Available })
}

func routeByID(rows []proto.ModelRoute, id string) (proto.ModelRoute, bool) {
	for _, r := range rows {
		if r.RouteID == id && id != "" {
			return r, true
		}
	}
	return proto.ModelRoute{}, false
}

func (m *Model) thinkingKey(r proto.ModelRoute) string {
	return strings.Join([]string{m.daemonKey(), r.BackendID, r.Provider, r.Model}, "\x00")
}

func (m *Model) preferredThinking(r proto.ModelRoute) string {
	if len(r.Thinking) == 0 {
		return ""
	}
	saved := config.RouteThinking.Values(&m.routeThinking)[m.thinkingKey(r)]
	for _, level := range []string{saved, "high", "medium", "xhigh"} {
		if level != "" && slices.Contains(r.Thinking, level) {
			return level
		}
	}
	return ""
}

func (m *Model) rememberThinking(key, level string) {
	if err := config.RouteThinking.Save(&m.routeThinking, key, level); err != nil {
		m.warn(m.tr("Could not save thinking preference", "思考档位偏好保存失败"))
	}
}

func (m *Model) speedPrefs() map[string]string {
	return config.RouteSpeed.Values(&m.routeSpeed)
}

// preferredSpeed is this client's saved native speed for the route, or ""
// (auto) when none is saved or the model no longer offers it.
func (m *Model) preferredSpeed(r proto.ModelRoute) string {
	if r.RouteID == "" || len(r.Speeds) == 0 {
		return ""
	}
	if level := m.speedPrefs()[m.thinkingKey(r)]; level != "auto" && slices.Contains(r.Speeds, level) {
		return level
	}
	return ""
}

// rememberSpeed saves an explicit level; "" (auto) clears the choice.
func (m *Model) rememberSpeed(r proto.ModelRoute, level string) error {
	return config.RouteSpeed.Save(&m.routeSpeed, m.thinkingKey(r), level)
}

// draftDefault is a suggestion, not a staged pick. A partial catalog may
// temporarily hide the saved route; never replace it with the fallback.
func (m *Model) draftDefault(rows []proto.ModelRoute, backend string) proto.ModelRoute {
	var saved string
	if key := m.daemonKey(); key != "" {
		saved = config.LastRoute.Values(&m.lastRoute)[key]
	}
	var first proto.ModelRoute
	for _, r := range rows {
		if !r.Available || r.RouteID == "" || backend != "" && r.BackendID != backend {
			continue
		}
		if r.RouteID == saved {
			return r
		}
		if first.RouteID == "" {
			first = r
		}
	}
	return first
}

func (m *Model) nextRoute(t *tab) (proto.ModelRoute, string) {
	rows := m.routeRows(t)
	meta := t.meta()
	id, level := t.nextID(), t.nextThinking
	if t.draftOnly() {
		id, level = t.draftRoute, t.draftThinking
		if id == "" {
			r := m.draftDefault(rows, t.handoffBackend)
			return r, m.preferredThinking(r)
		}
	}
	owner := t.routeOwner()
	if t.session != "" && (owner == "" || owner == "mixed" || t.nextBackend != "" && t.nextBackend != owner) {
		return proto.ModelRoute{}, ""
	}
	if t.session != "" && id == "" {
		// A tab with no local preference can infer only a unique route
		// for the recorded native model on its original instance.
		var match proto.ModelRoute
		if meta.Model.ID == "" || meta.Model.Provider == "" {
			return match, ""
		}
		for _, r := range rows {
			if r.Available && r.Provider == meta.Model.Provider && r.Model == meta.Model.ID {
				if match.RouteID != "" {
					return proto.ModelRoute{}, ""
				}
				match = r
			}
		}
		return match, m.preferredThinking(match)
	}
	r, ok := routeByID(rows, id)
	if !ok && t.session != "" && !m.routeCatalogReady(t) && (id == meta.ActiveRoute || t.nextBackend == owner) {
		return proto.ModelRoute{RouteID: id, BackendID: owner}, level
	}
	if t.handoffBackend != "" && r.BackendID != t.handoffBackend {
		return proto.ModelRoute{}, level
	}
	if t.session == "" && t.draftRoute == "" && !r.Available {
		return proto.ModelRoute{}, level
	}
	// Recheck a staged or restored selection against the latest directory.
	// Don't rewrite the snapshot, saved preference or already submitted input.
	// A project preview can identify a live model, not certify its levels.
	known := r.RouteID != "" && (meta.Phase != proto.PhaseLive || t.footer.modelsFor == t.session)
	unsupported := known && level != "" && !slices.Contains(r.Thinking, level)
	if unsupported || level == "" && (t.session == "" || t.nextRouteID == "") {
		level = m.preferredThinking(r)
	}
	return r, level
}
func (m *Model) routeLabel(t *tab, id string) string {
	if r, ok := routeByID(m.routeRows(t), id); ok {
		key := routeLabelKey(r)
		for _, other := range m.routeRows(t) {
			if other.RouteID != id && routeLabelKey(other) == key {
				return key[0] + " · " + key[1] + " · " + line(r.Provider)
			}
		}
		return key[0] + " · " + key[1]
	}
	return line(id)
}
func routeLabelKey(r proto.ModelRoute) [2]string { return [2]string{line(r.BackendID), line(r.Model)} }
func routeModel(r proto.ModelRoute) view.ModelInfo {
	return view.ModelInfo{Provider: r.Provider, ID: r.Model, Name: r.Name}
}

func backendName(r proto.ModelRoute) string {
	if name := line(r.BackendName); name != "" {
		return name
	}
	return line(r.BackendID)
}

// The footer follows the next selection, not the writer of the current turn.
// A single backend is not named: every model belongs to it.
func (m *Model) footerBackend(t *tab) string {
	r, _ := m.nextRoute(t)
	backendID := cmp.Or(r.BackendID, t.handoffBackend)
	if backendID == "" {
		return ""
	}
	all := m.routeRows(t)
	if pv := m.previews[t.cwd]; pv != nil && len(pv.Routes) > 0 {
		all = pv.Routes
	}
	var sources []string
	if r.RouteID == "" && t.handoffBackend != "" {
		sources = []string{t.handoffBackend}
	}
	filters := backendChoices(all, sources)
	if len(filters) < 2 && !t.actions().Handoff && t.handoffBackend == "" {
		return ""
	}
	if short := m.backendShort(backendID); short != "" {
		return short
	}
	for _, b := range filters {
		if b.id == backendID {
			return b.label
		}
	}
	if r.RouteID != "" {
		return backendName(r)
	}
	return line(backendID)
}

// Display names can collide (including after terminal sanitization). The key
// used for filtering and selecting always remains the original wire identity.
func (m *Model) backendFilters(t *tab) []pickerFilter {
	filters := backendChoices(m.routeRows(t), nil)
	if len(filters) < 2 {
		return nil
	}
	return append([]pickerFilter{{label: m.tr("All", "全部")}}, filters...)
}

// History may include instances that no longer offer any model routes.
func backendChoices(routes []proto.ModelRoute, sources []string) []pickerFilter {
	seen := map[string]bool{}
	count := map[string]int{}
	var filters []pickerFilter
	add := func(r proto.ModelRoute) {
		if r.BackendID == "" || seen[r.BackendID] {
			return
		}
		seen[r.BackendID] = true
		label := backendName(r)
		count[label]++
		filters = append(filters, pickerFilter{r.BackendID, label})
	}
	for _, r := range routes {
		add(r)
	}
	for _, id := range sources {
		add(proto.ModelRoute{BackendID: id})
	}
	for i, b := range filters {
		if count[b.label] > 1 {
			filters[i].label += " (" + line(b.id) + ")"
		}
	}
	return filters
}

func (m *Model) routeOptions(t *tab) ([]footerOption, int, bool) {
	rows := m.routeRows(t)
	filters := m.backendFilters(t)
	grouped := len(filters) > 0 && t.footer.backend == ""
	var groups map[string][]footerOption
	if grouped {
		groups = make(map[string][]footerOption, len(filters)-1)
	}
	selected, _ := m.nextRoute(t)
	counts := map[[2]string]int{}
	for _, r := range rows {
		counts[routeLabelKey(r)]++
	}
	opts := make([]footerOption, 0, len(rows))
	w := 0
	for _, r := range rows {
		if len(filters) > 0 && t.footer.backend != "" && t.footer.backend != r.BackendID {
			continue
		}
		o := footerOption{label: line(r.Model), route: r.RouteID, selected: selected.RouteID == r.RouteID, disabled: !r.Available}
		if counts[routeLabelKey(r)] > 1 {
			o.label += " · " + line(r.Provider)
		}
		if !r.Available {
			o.detail = line(r.Reason)
			if o.detail == "" {
				o.detail = m.tr("unavailable", "不可用")
			}
		}
		if grouped {
			groups[r.BackendID] = append(groups[r.BackendID], o)
		} else {
			opts = append(opts, o)
		}
		w = max(w, ansi.StringWidth(o.label)+ansi.StringWidth(o.detail)+3)
	}
	if grouped {
		// Match the tab order even if the catalog interleaves backends.
		for _, b := range filters[1:] {
			opts = append(opts, footerOption{label: b.label, heading: true})
			opts = append(opts, groups[b.id]...)
			w = max(w, ansi.StringWidth(b.label))
		}
	}
	return opts, w, m.routeCatalogReady(t)
}
func (m *Model) chooseRoute(t *tab, id, level string) tea.Cmd {
	// Even selecting a model implicitly stages a preferred thinking level.
	if t.meta().ReadOnly {
		return m.warn(m.tr("Read-only; cannot switch models", "只读，不能切换模型"))
	}
	if t.meta().Phase == proto.PhaseLive && t.footer.modelsFor != t.session {
		if t.footer.loading {
			return m.warn(m.tr("Loading thinking levels…", "正在加载思考档位…"))
		}
		return m.warn(m.tr("Open /model to load models · draft kept", "请在 /model 加载模型 · 草稿已保留"))
	}
	r, ok := routeByID(m.catalogRows(t), id)
	if !ok || !r.Available {
		return m.warn(m.tr("Route unavailable", "路由不可用"))
	}
	if owner := t.routeOwner(); (t.session != "" || t.logicalID != "") && (owner == "" || owner == "mixed" || r.BackendID != owner) {
		return m.warn(m.tr("Cannot switch backends in an existing session · use /handoff", "已有会话不能切换后端 · 请使用 /handoff"))
	}
	// Only a model pick supplies no level. Thinking changes also stage
	// the current route, but must not make it the next draft default.
	modelPick := level == ""
	if modelPick {
		level = m.preferredThinking(r)
	} else if !slices.Contains(r.Thinking, level) {
		return m.warn(m.tr("Unsupported thinking level", "不支持该思考档位"))
	}
	if t.session == "" {
		if !t.draftOnly() {
			return nil
		}
		t.draftRoute = id
		t.draftThinking = level
		if t.handoffBackend != "" {
			t.handoffBackend = r.BackendID
		}
		m.notice(line(r.BackendName) + " · " + line(r.Model))
	} else {
		if !t.ready {
			return nil
		}
		t.nextBackend, t.nextRouteID, t.nextThinking = r.BackendID, id, level
	}
	if !modelPick {
		m.rememberThinking(m.thinkingKey(r), level)
	} else if key := m.daemonKey(); key != "" {
		if err := config.LastRoute.Save(&m.lastRoute, key, id); err != nil {
			return tea.Batch(m.syncCommandPreview(t), m.warn(m.tr("Could not save model preference", "模型偏好保存失败")))
		}
	}
	return m.syncCommandPreview(t)
}

func nextThinking(levels []string, current string) string {
	return levels[(slices.Index(levels, current)+1)%len(levels)]
}

func (m *Model) noModelsHint() string {
	return m.tr("No usable models · run mogud doctor on the daemon host to check the configured backends", "没有可用模型 · 请在 daemon 主机上运行 mogud doctor 检查后端配置")
}

func (m *Model) cycleRoute(t *tab, step int) tea.Cmd {
	rows := m.routeRows(t)
	if len(rows) == 0 {
		return m.openFooter(t)
	}
	r, _ := m.nextRoute(t)
	i := slices.IndexFunc(rows, func(x proto.ModelRoute) bool { return x.RouteID == r.RouteID })
	for k := 1; k <= len(rows); k++ {
		x := rows[((i+k*step)%len(rows)+len(rows))%len(rows)]
		if x.Available {
			return m.chooseRoute(t, x.RouteID, "")
		}
	}
	return nil
}
func (m *Model) routeLevel(t *tab, level string) tea.Cmd {
	r, cur := m.nextRoute(t)
	if level == actCycle {
		if len(r.Thinking) == 0 {
			return nil
		}
		level = nextThinking(r.Thinking, cur)
	}
	if level == "" {
		return nil
	}
	return m.chooseRoute(t, r.RouteID, level)
}
