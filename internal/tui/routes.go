package tui

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func operationID() string { var id [16]byte; rand.Read(id[:]); return hex.EncodeToString(id[:]) }
func historyKey(id, file string) string {
	if id != "" {
		return "logical:" + id
	}
	if file != "" {
		return filepath.Clean(file)
	}
	return ""
}

func (m *Model) beginNegotiation() bool {
	m.negotiating = slices.Contains(m.info.Features, proto.FeatureLogicalSessions)
	return m.negotiating
}
func (m *Model) nativeHandoff() bool {
	return m.routes && slices.Contains(m.info.Features, proto.FeatureNativeHandoff)
}
func (m *Model) negotiate() tea.Cmd {
	f := []string{proto.FeatureLogicalSessions}
	if slices.Contains(m.info.Features, proto.FeatureModelRoutes) {
		f = append(f, proto.FeatureModelRoutes)
	}
	return m.call(request{method: proto.MethodClientEnableFeatures}, proto.ClientFeatures{Features: f})
}
func (m *Model) negotiated(f proto.ClientFeatures) tea.Cmd {
	m.negotiating = false
	m.logical = slices.Contains(f.Features, proto.FeatureLogicalSessions)
	m.routes = m.logical && slices.Contains(f.Features, proto.FeatureModelRoutes)
	cmds := []tea.Cmd{m.bootRequests()}
	if m.reattach {
		m.reattach = false
		for _, t := range m.tabs {
			cmds = append(cmds, m.attachTab(t))
			if m.routes {
				cmds = append(cmds, m.queryOperations(t, false))
			}
		}
	}
	return tea.Batch(cmds...)
}

const (
	actInspectReceipt = "inspect-receipt"
	actCreateCheck    = "create-check"
)

// Acknowledging uncertainty does not prove that creation failed.
func (m *Model) creationNotice(t *tab, s proto.OperationStatus) {
	switch {
	case s.State == "not_written":
		m.notifyCreation(t, levelWarning, m.tr("Session not created · draft kept, you can send again", "未创建会话 · 草稿已保留，可重新发送"))
	case s.State == "discarded_empty":
		m.notifyCreation(t, levelWarning, m.tr("Empty session removed · draft kept, you can send again", "空会话已清理 · 草稿已保留，可重新发送"))
	case s.State == "bound" && s.LogicalID != "":
		// Reopening may already be complete by the time the tab is shown.
		if t == m.cur {
			m.notifyCreation(t, levelInfo, m.tr("Session created · reopening it without sending the draft", "会话已创建 · 正在重新打开，草稿未发送"))
		} else {
			m.notifyCreation(t, levelInfo, m.tr("Session created · draft not sent", "会话已创建 · 草稿未发送"))
		}
	case s.State == "acknowledged":
		m.notifyCreation(t, levelWarning, m.tr("The session may already exist · check before sending again", "会话可能已创建，再次发送前请核对"))
	default:
		m.notifyCreation(t, levelWarning, m.creationUnconfirmed())
	}
}

func (m *Model) creationUnconfirmed() string {
	key := m.keyLabel("mogu.session.pending")
	return m.tr("Creation unconfirmed · draft not sent · "+key+" to check the receipt", "创建结果未确认 · 草稿未发送 · 按 "+key+" 查询回执")
}

func (m *Model) queryOperation(t *tab, id string, inspect bool) tea.Cmd {
	r := request{method: proto.MethodOperationsGet, tab: t.id, op: id}
	if id == t.creationID {
		r.action = actCreateCheck
	} else if inspect {
		r.action = actInspectReceipt
	}
	return m.call(r, proto.OperationRef{OperationID: id})
}

func (m *Model) queryOperations(t *tab, inspect bool) tea.Cmd {
	ids := map[string]bool{}
	if t.creationID != "" {
		ids[t.creationID] = true
	}
	for id, op := range t.operations {
		if !inspect || operationOutstanding(t.pendingStatus(op)) {
			ids[id] = true
		}
	}
	if !inspect {
		for id := range t.unsent {
			ids[id] = true
		}
	}
	for id := range t.uncertain {
		if t.needsReceipt(id) {
			ids[id] = true
		}
	}
	if inspect {
		for _, o := range t.meta().PendingOperations {
			if operationUnknown(t.pendingStatus(o)) {
				ids[o.OperationID] = true
			}
		}
	}
	var cmds []tea.Cmd
	for id := range ids {
		cmds = append(cmds, m.queryOperation(t, id, inspect))
	}
	return tea.Batch(cmds...)
}
func (m *Model) routeRows(t *tab) []proto.ModelRoute {
	if t.session != "" && t.footer.modelsFor == t.session {
		return t.footer.models.Routes
	}
	if pv := m.previews[t.cwd]; pv != nil {
		return pv.Routes
	}
	return nil
}
func (m *Model) routeCatalogReady(t *tab) bool {
	return (t.session != "" && t.footer.modelsFor == t.session) || m.previewFor(t) != nil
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
	if level := m.speedPrefs()[m.thinkingKey(r)]; slices.Contains(codexFastLevels, level) && slices.Contains(r.Speeds, level) {
		return level
	}
	return ""
}

// rememberSpeed saves an explicit level; "" (auto) clears the choice.
func (m *Model) rememberSpeed(r proto.ModelRoute, level string) error {
	return config.RouteSpeed.Save(&m.routeSpeed, m.thinkingKey(r), level)
}

// submitSpeed validates the saved speed against the catalog route being sent.
func (m *Model) submitSpeed(t *tab, id, intent string) string {
	if intent != "next" {
		return ""
	}
	// routeRows already uses the workspace preview until the session's
	// own catalog is available. Never override a narrower live catalog.
	r, _ := routeByID(m.routeRows(t), id)
	return m.preferredSpeed(r)
}

func (m *Model) selectedRoute(t *tab) (proto.ModelRoute, string) {
	rows := m.routeRows(t)
	meta := t.meta()
	id, level := meta.SelectedRoute, meta.SelectedThinking
	if t.session == "" && t.logicalID == "" {
		id, level = t.draftRoute, t.staged.thinking
		if id == "" && t.staged.model.ID != "" {
			return proto.ModelRoute{}, level
		} // A legacy provider/model pair cannot authenticate an instance.
		if id == "" {
			// A partial preview can contain only a different instance.
			// Current is a primary Pi hint, not authority to replace a default.
			if pv := m.previews[t.cwd]; pv != nil {
				id = pv.DefaultRoute
			}
		}
	}
	if t.session != "" && id == "" {
		// Imported sessions may have no Mogu selection. Only a unique route
		// on the original instance can inherit the recorded native model.
		var match proto.ModelRoute
		if meta.Source == "" || meta.Source == "mixed" || meta.Model.ID == "" || meta.Model.Provider == "" {
			return match, ""
		}
		for _, r := range rows {
			if r.Available && r.BackendID == meta.Source && r.Provider == meta.Model.Provider && r.Model == meta.Model.ID && (meta.Thinking == "" || slices.Contains(r.Thinking, meta.Thinking)) {
				if match.RouteID != "" {
					return proto.ModelRoute{}, ""
				}
				match = r
			}
		}
		return match, meta.Thinking
	}
	r, _ := routeByID(rows, id)
	if t.session == "" && t.draftRoute == "" && !r.Available {
		return proto.ModelRoute{}, level
	}
	// Recheck a staged or restored selection against the latest directory.
	// Don't rewrite the snapshot, saved preference or already submitted input.
	// A project preview can identify a live model, not certify its levels.
	known := r.RouteID != "" && (meta.Phase != proto.PhaseLive || t.footer.modelsFor == t.session)
	unsupported := known && level != "" && !slices.Contains(r.Thinking, level)
	if unsupported || t.session == "" && level == "" {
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
	if !m.routes {
		return ""
	}
	r, _ := m.selectedRoute(t)
	filters := m.backendFilters(t)
	if r.RouteID == "" || r.BackendID == "" || len(filters) == 0 {
		return ""
	}
	for _, b := range filters {
		if b.id == r.BackendID {
			return b.label
		}
	}
	return backendName(r)
}

// Display names can collide (including after terminal sanitization). The key
// used for filtering and selecting always remains the original wire identity.
func (m *Model) backendFilters(t *tab) []pickerFilter {
	if !m.routes {
		return nil
	}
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
	selected, _ := m.selectedRoute(t)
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
		o := footerOption{label: line(r.Model), model: routeModel(r), route: r.RouteID, selected: selected.RouteID == r.RouteID, disabled: !r.Available}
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
	if t.meta().Phase == proto.PhaseLive && t.footer.modelsFor != t.session {
		if t.footer.loading {
			return m.warn(m.tr("Loading thinking levels…", "正在加载思考档位…"))
		}
		return m.openFooter(t)
	}
	r, ok := routeByID(m.routeRows(t), id)
	if !ok || !r.Available {
		return m.warn(m.tr("Route unavailable", "路由不可用"))
	}
	explicit := level != ""
	if !explicit {
		level = m.preferredThinking(r)
	} else if !slices.Contains(r.Thinking, level) {
		return m.warn(m.tr("Unsupported thinking level", "不支持该思考档位"))
	}
	if t.session == "" {
		if !t.draftOnly() {
			return nil
		}
		t.draftRoute = id
		t.staged = staged{thinking: level}
		m.notice(line(r.BackendName) + " · " + line(r.Model))
		if explicit {
			m.rememberThinking(m.thinkingKey(r), level)
		}
		return nil
	}
	if !t.ready || t.footer.setting {
		return nil
	}
	if m.nativeHandoff() {
		t.localRoute, t.localThinking = id, level
		if explicit {
			m.rememberThinking(m.thinkingKey(r), level)
		}
		return nil
	}
	t.localRoute, t.localThinking = "", ""
	v := t.meta().SelectionVersion
	t.footer.setting = true
	req := request{method: proto.MethodSessionSelectRoute, tab: t.id, session: t.session, action: actFooter}
	if explicit {
		req.thinkingKey, req.thinking = m.thinkingKey(r), level
	}
	return m.call(req, proto.SelectRouteParams{Session: t.session, RouteID: id, Thinking: level, ExpectedSelectionVersion: &v})
}

// Derive the hint from this tab's next route so it disappears on a switch
// back or when the tab follows the destination receipt.
func (m *Model) handoffHint(t *tab) string {
	if !m.routes || !t.ready || t.session == "" {
		return ""
	}
	meta := t.meta()
	rows := m.routeRows(t)
	source := meta.Source
	if source == "mixed" {
		active, _ := routeByID(rows, meta.ActiveRoute)
		source = active.BackendID
	}
	next, ok := routeByID(rows, meta.SelectedRoute)
	if !ok || !next.Available || source == "" || next.BackendID == "" || next.BackendID == source {
		return ""
	}
	target := line(next.BackendID)
	if !m.nativeHandoff() {
		return m.tr("Next send may share a history excerpt with ", "下次发送可能会把历史节选交给 ") + target
	}
	return m.tr("Next send → ", "下次发送 → ") + target + m.tr(" · New session with history excerpt · Reconnecting won't follow the queued handoff", " · 新建会话并带上历史节选 · 重连后不跟随原排队交接")
}

func (m *Model) cycleRoute(t *tab, step int) tea.Cmd {
	rows := m.routeRows(t)
	if len(rows) == 0 {
		return m.openFooter(t)
	}
	r, _ := m.selectedRoute(t)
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
	r, cur := m.selectedRoute(t)
	if level == actCycle {
		if len(r.Thinking) == 0 {
			return nil
		}
		level = nextThinking(r.Thinking, cur)
	}
	return m.chooseRoute(t, r.RouteID, level)
}
func (m *Model) submitStep(t *tab, id string, v uint64, intent, text, draft string, images []view.Image) step {
	if t.echo != nil {
		t.echo.from = t.snapshot.ItemBase + len(t.snapshot.Items)
	}
	op := operationID()
	t.sendingOp = op
	maputil.Put(&t.unsent, op, echo{source: t.logicalID, draft: draft, images: images})
	maputil.Put(&t.operations, op, proto.OperationStatus{OperationID: op, LogicalID: t.logicalID, RouteID: id, State: "submitting"})
	speed := m.submitSpeed(t, id, intent)
	p := proto.SubmitParams{Speed: speed, Session: t.session, RouteID: id, ExpectedSelectionVersion: &v, OperationID: op, Intent: intent, Text: text, Images: images}
	if m.nativeHandoff() {
		p.LocalRoute = true
		_, p.Thinking = m.selectedRoute(t)
	}
	return step{request{method: proto.MethodSessionSubmit, session: t.session, tab: t.id, draft: draft, op: op}, p}
}
func inputRejectedBeforeWrite(e *proto.Error) bool {
	if e.Code == proto.CodeUnavailable {
		switch e.Reason {
		case "history_checkpoint_unverified", "logical_session_required", "negotiation_required",
			"unverified_identity", "not_primary_pi", "cwd_changed", "read_only":
			return true
		}
	}
	return commonAdmissionRefusal(e)
}

func commonAdmissionRefusal(e *proto.Error) bool {
	switch e.Code {
	case proto.CodeBadRequest, proto.CodeReadOnly, proto.CodeNotFound:
		return true
	}
	return e.Code == proto.CodeUnavailable && slices.Contains([]string{"binding_closing", "identity_pending", "history_unavailable", "binding_changed", "cleanup_pending",
		"selection_conflict", "unsupported_images", "queue_limit", "active_route_mismatch", "unsupported_intent",
		"handoff_required", "unlocated_cwd", "settings_pending", "unsupported_thinking", "route_unavailable",
		"model_catalog_timeout", "model_catalog_unavailable"}, e.Reason)
}

// A failed turn can follow delivery. Only reasons proved before the
// dispatch permit (or a definite negative write receipt) return the body.
func failedBeforeWrite(reason string) bool {
	return slices.Contains([]string{"not_accepted", "writer_unavailable", "writer_closed", "preparation_failed", "writer_busy", "settings_unconfirmed",
		"route_unavailable", "unsupported_images", "unsupported_thinking", "binding_changed", "history_unavailable", "cleanup_pending",
		"model_catalog_timeout", "model_catalog_unavailable", "handoff_unavailable", "handoff_budget",
		"handoff_credential_material", "handoff_unextractable_text", "handoff_unverified",
		"handoff_model_unconfirmed", "handoff_model_window_unconfirmed", "handoff_model_text_input_unconfirmed", "handoff_image_readback_unsupported",
		"source_unavailable", "source_unverified", "source_tail_unverified", "target_unverified",
		"dispatch_fenced", "dispatch_paused", "target_receipt_missing"}, reason)
}

func (m *Model) receiptNotice(s proto.OperationStatus) bool {
	switch {
	case s.State == "acknowledged":
		m.notice(m.tr("Uncertainty acknowledged · waiting ended, not resent", "已知悉不确定结果 · 等待已结束，未重发"))
	case s.State == "failed" && s.Reason == "interrupted":
		m.warn(m.tr("Turn interrupted (input delivered, not resent)", "轮次被中断（输入已送达，未重发）"))
	default:
		return false
	}
	return true
}
func operationUnknown(s proto.OperationStatus) bool {
	return s.State == "unknown" || s.State == "accepted" && s.Reason == "terminal_unknown"
}

func operationOutstanding(s proto.OperationStatus) bool {
	return operationUnknown(s) || s.State == "send_attempting" || s.State == "submitting"
}
func (t *tab) orderedStatus(s proto.OperationStatus) proto.OperationStatus {
	if prev := t.latest[s.OperationID]; s.Seq != 0 && prev.Seq > s.Seq {
		return prev
	}
	return s
}

// PendingOperations belongs to the last meta frame. An acknowledge reply
// can arrive before that snapshot is replaced, even on a peer without seq.
func (t *tab) pendingStatus(s proto.OperationStatus) proto.OperationStatus {
	if prev := t.latest[s.OperationID]; prev.State == "acknowledged" && (s.Seq == 0 || prev.Seq == 0) {
		return prev
	}
	return t.orderedStatus(s)
}

func (t *tab) hasQueuedNext() bool {
	return slices.ContainsFunc(t.meta().PendingOperations, func(op proto.OperationStatus) bool {
		return t.pendingStatus(op).State == "queued"
	})
}

// Copy the displayed generation: the command may run after another patch.
func (t *tab) stopEpoch() *uint64 {
	if epoch := t.meta().BindingEpoch; epoch != 0 {
		return &epoch
	}
	return nil
}

func (t *tab) runningOperation() string {
	states := make(map[string]proto.OperationStatus)
	for _, s := range t.meta().PendingOperations {
		states[s.OperationID] = t.pendingStatus(s)
	}
	for id, local := range t.operations {
		local = t.pendingStatus(local)
		if s, ok := states[id]; ok && s.State != local.State {
			if s.Seq == 0 || local.Seq == 0 || s.Seq == local.Seq {
				if s.State == "accepted" || local.State == "accepted" {
					return "" // Conflicting receipts with no ordering evidence.
				}
			} else if s.Seq > local.Seq {
				continue
			}
		}
		states[id] = local
	}
	var running string
	for id, s := range states {
		owner := cmp.Or(s.TargetLogicalID, s.LogicalID)
		if owner != "" && owner != t.logicalID {
			continue
		}
		if s.State == "accepted" {
			if running != "" || id == "" {
				return ""
			}
			running = id
		}
	}
	return running
}

func (t *tab) rememberStatus(s proto.OperationStatus) {
	if s.Seq != 0 || s.State == "acknowledged" {
		maputil.Put(&t.latest, s.OperationID, s)
	} else {
		delete(t.latest, s.OperationID)
	}
}

// Reconcile only on replacement meta. Transcript-only patches say nothing
// about pending inputs. A live submit may not have reached admission yet.
func (m *Model) reconcileOperations(t *tab) tea.Cmd {
	var cmds []tea.Cmd
	pending := make(map[string]bool, len(t.meta().PendingOperations))
	for _, o := range t.meta().PendingOperations {
		pending[o.OperationID] = true
		if cmd := m.operationUpdate(t, t.pendingStatus(o)); cmd != nil {
			if !t.ready {
				return cmd // the remaining metadata belongs to the previous session
			}
			cmds = append(cmds, cmd)
		}
	}
	if id := t.sendingOp; id != "" && !pending[id] && t.operations[id].State != "submitting" {
		// This input was observed by the daemon and is no longer pending.
		// Its late reply must not own the editor for another operation.
		t.sending, t.sendingOp, t.echo = false, "", nil
	}
	for id, op := range t.operations {
		if pending[id] || id == t.sendingOp {
			continue
		}
		if t.switchOp != "" && op.State == "queued" && op.LogicalID != t.logicalID && op.TargetLogicalID == "" {
			// The source still holds this queue until the first prompt is accepted.
			continue
		}
		delete(t.operations, id)
		if t.echo != nil && t.echo.acceptedOp == id {
			t.echo, t.dirty = nil, true
		}
		// Absence settles the pending UI, not the delivery outcome. A
		// delayed terminal receipt can still return a held draft once.
		_, held := t.unsent[id]
		_, uncertain := t.uncertain[id]
		if held || uncertain {
			cmds = append(cmds, m.queryOperation(t, id, false))
		}
	}
	return tea.Batch(cmds...)
}

var unsentReasons = map[string]text{
	"settings_unconfirmed":                 {"Could not confirm the model or thinking level. Check your selection and send again.", "无法确认模型或思考档位，请核对后重新发送。"},
	"unsupported_thinking":                 {"The selected model does not support this thinking level. Choose another in /model.", "当前模型不支持所选思考档位，请在 /model 中重选。"},
	"unsupported_images":                   {"Choose a model that accepts images or remove the attachments.", "请选择支持图片的模型，或移除图片附件。"},
	"handoff_credential_material":          {"Required history may contain sensitive data. Switch back to continue or start a new session on the target backend.", "必要历史可能含敏感信息。可切回原后端继续，或在目标后端新建会话。"},
	"handoff_budget":                       {"Required history exceeds the handoff limit. Choose a larger context or start a new session.", "必要历史超出交接容量，请选择上下文更大的模型或新建会话。"},
	"handoff_model_window_unconfirmed":     {"Check the target model's context size.", "无法确认目标模型的上下文大小，请检查模型配置。"},
	"handoff_model_unconfirmed":            {"Check the target model in /model.", "无法确认目标模型可用，请在 /model 中检查。"},
	"handoff_model_text_input_unconfirmed": {"Check the target model in /model.", "无法确认目标模型可用，请在 /model 中检查。"},
	"handoff_image_readback_unsupported":   {"Cannot verify images during handoff. Send text first.", "交接时无法核验图片附件，请先发送纯文字。"},
	"handoff_unextractable_text":           {"Required history has no usable text. Switch back or start a new session with the necessary context.", "必要历史中有无法提取的文字。可切回原后端，或新建会话补充上下文。"},
	"source_tail_unverified":               {"The source history may have changed. Check its latest messages before sending again.", "原会话末尾可能有变化，请核对最新消息后再发送。"},
	"target_unverified":                    {"Cannot confirm the target session is ready. Switch back or start a new session on the target backend.", "无法确认目标会话已就绪。可切回原后端，或在目标后端新建会话。"},
	"handoff_unverified":                   {"Cannot verify the handoff. Reopen the source session and check its history.", "交接准备未通过核验，请重新打开原会话并检查历史。"},
}

func (m *Model) unsentWarning(t *tab, reason string) string {
	if reason == "unsupported_thinking" && t != nil && m.routes {
		t.footer.invalidateModels()
		t.footer.refresh = true
	}
	return m.tr("Not sent · draft restored · ", "未发送，草稿已恢复 · ") + m.unsentReason(reason)
}

func (m *Model) unsentReason(reason string) string {
	if message, ok := unsentReasons[reason]; ok {
		return m.say(message)
	}
	return line(reason)
}

// An input queued on the old handle can be cancelled while the target
// asks for approval. Its original tab still owns the draft and attachments.
func (t *tab) ownsInput(s proto.OperationStatus) bool {
	return s.LogicalID != "" && (t.unsent[s.OperationID].source == s.LogicalID || t.uncertain[s.OperationID].source == s.LogicalID)
}

func (t *tab) matchesOperation(s proto.OperationStatus) bool {
	return t.logicalID == s.LogicalID || s.TargetLogicalID != "" && t.logicalID == s.TargetLogicalID || t.ownsInput(s)
}

func (m *Model) operationUpdate(t *tab, s proto.OperationStatus) tea.Cmd {
	if t == nil || s.OperationID == "" || !t.matchesOperation(s) || t.orderedStatus(s).Seq != s.Seq {
		return nil
	}
	t.rememberStatus(s)
	if t.echo != nil && t.echo.acceptedOp != "" && t.echo.acceptedOp == s.OperationID && s.State != "accepted" {
		t.echo, t.dirty = nil, true
	}
	_, tracked := t.operations[s.OperationID]
	body, held := t.unsent[s.OperationID]
	saved, uncertain := t.uncertain[s.OperationID]
	if !tracked && !held && !uncertain && t.switchOp != s.OperationID {
		return nil
	}
	unsent := s.State == "cancelled" || s.State == "interrupted_unsent" || s.State == "failed" && failedBeforeWrite(s.Reason)
	delivered := s.State == "accepted" || s.State == "completed" || s.State == "settled" || s.State == "failed" && (s.Reason == "interrupted" || s.Reason == "turn_failed")
	switch {
	case unsent:
		if held || uncertain {
			if uncertain {
				body = saved
			}
			t.restoreDraft(body.draft, body.images)
			delete(t.unsent, s.OperationID)
			delete(t.uncertain, s.OperationID)
			m.warn(m.unsentWarning(t, s.Reason))
		}
	case delivered:
		delete(t.unsent, s.OperationID)
		delete(t.uncertain, s.OperationID)
	case s.State == "unknown" || s.State == "failed" || s.State == "acknowledged":
		m.holdOperation(t, s.OperationID)
	}
	switch s.State {
	case "failed", "cancelled", "interrupted_unsent", "completed", "settled", "acknowledged":
		delete(t.operations, s.OperationID)
	default:
		if tracked {
			t.operations[s.OperationID] = s
		}
	}
	if !m.nativeHandoff() || s.TargetLogicalID == "" || s.TargetLogicalID == s.LogicalID {
		return nil
	}
	if t.switchOp == s.OperationID && (unsent || delivered || s.State == "acknowledged") {
		t.switchOp = ""
		if unsent {
			return m.switchNative(t, s.LogicalID)
		}
		if t.ready {
			return m.releasePrevious(t)
		}
	}
	if t.logicalID == s.LogicalID && (delivered || s.State == "send_attempting") && m.byLogical(s.TargetLogicalID) == nil {
		// Codex can require an approval before acknowledging the first
		// message. Open its actual session, then roll back on proven refusal.
		if !delivered {
			t.switchOp = s.OperationID
		}
		return m.switchNative(t, s.TargetLogicalID)
	}
	return nil
}
func (m *Model) canSelectUnbound(t *tab) bool {
	s := t.snapshot.Meta
	return m.routes && t.ready && t.logicalID != "" && s.SelectedRoute == "" && s.Owner == "" && s.Availability == "available"
}

// A file-backed, unsegmented Pi binding has the legacy steer/followUp
// capabilities. For other bindings the wire does not certify followUp or
// steer; use next rather than guessing a capability from an instance label.
func routedIntent(t *tab, follow bool) string {
	s := t.meta()
	// Advertised steering and follow-up capabilities concern the active
	// selection only. A different local model or effort must wait its turn.
	if t.localRoute != "" && (s.ActiveRoute != t.localRoute || t.localThinking != t.snapshot.Meta.SelectedThinking) {
		return "next"
	}
	if s.Intents != nil {
		intent := "next"
		if follow {
			intent = "followUp"
		} else if s.Busy {
			intent = "steer"
		}
		if slices.Contains(s.Intents, intent) {
			return intent
		}
		if slices.Contains(s.Intents, "next") {
			return "next"
		}
		return ""
	}
	if !s.Busy || s.SwitchState != "" || s.QueuePaused || s.SelectedRoute == "" || s.ActiveRoute != s.SelectedRoute || s.Source == "" || s.File == "" {
		return "next"
	}
	levelMatches := s.SelectedThinking == s.Thinking
	for _, o := range s.PendingOperations {
		o = t.pendingStatus(o)
		if o.State == "queued" {
			return "next"
		}
		if o.State == "accepted" && o.RouteID == s.ActiveRoute {
			if o.Thinking != s.SelectedThinking {
				return "next"
			}
			levelMatches = true
		}
	}
	if !levelMatches {
		return "next"
	}
	for _, o := range t.operations {
		if o.State == "queued" {
			return "next"
		}
	}
	if slices.ContainsFunc(t.snapshot.Items, func(i view.Item) bool { return i.SegmentID != "" }) {
		return "next"
	}
	if follow {
		return "followUp"
	}
	return "steer"
}
func (m *Model) checkRouteSend(t *tab, images []view.Image) bool {
	if t.creationID != "" {
		m.notifyCreation(t, levelWarning, m.creationUnconfirmed())
		return false
	}
	if t.meta().Availability != "" && t.meta().Availability != "available" {
		m.warn(m.tr("Session unavailable or unresolved · draft kept", "会话不可用或结果待核实 · 草稿已保留"))
		return false
	}
	if t.footer.setting {
		m.warn(m.tr("Waiting for route settings · draft kept", "正在等待路由设置 · 草稿已保留"))
		return false
	}
	// The directory describes choices and capabilities, not write permission
	// for plain text on an already selected route.
	if t.session != "" && t.meta().SelectedRoute != "" && len(images) == 0 {
		return true
	}
	r, _ := m.selectedRoute(t)
	if !r.Available || len(images) > 0 && !r.Images {
		switch {
		case !m.routeCatalogReady(t) && (t.footer.previewing || t.footer.loading):
			m.warn(m.tr("Loading models… · draft kept", "正在加载模型… · 草稿已保留"))
		case m.routeCatalogReady(t) && !m.hasUsableRoutes(t):
			m.warn(m.noModelsHint() + m.tr(" · draft kept", " · 草稿已保留"))
		case !m.routeCatalogReady(t):
			m.warn(m.tr("Open /model to load models · draft kept", "请在 /model 加载模型 · 草稿已保留"))
		case len(images) == 0:
			m.warn(m.tr("Choose a model in /model before sending · draft kept", "发送前请在 /model 中选择模型 · 草稿已保留"))
		default:
			m.warn(m.tr("Select an available route supporting this input in /model · draft kept", "请在 /model 选择支持此输入的可用路由 · 草稿已保留"))
		}
		return false
	}
	return true
}
func (m *Model) cancelNext(t *tab) tea.Cmd {
	for _, o := range t.meta().PendingOperations {
		o = t.pendingStatus(o)
		if o.State == "queued" {
			return m.call(request{method: proto.MethodSessionCancelPending, session: t.session, op: o.OperationID}, proto.OperationRef{Session: t.session, OperationID: o.OperationID})
		}
	}
	return m.warn(m.tr("No matching unsent operation", "没有匹配的未发送操作"))
}

const (
	pendingInspect = "inspect"
	pendingResume  = "resume"
)

func (t *tab) needsReceipt(id string) bool {
	o, ok := t.latest[id]
	if !ok {
		o = t.operations[id]
	}
	return o.State == "" || operationOutstanding(o)
}

// Never let a receipt query resume a queue. Both actions require a user
// gesture and the current tab still has to own the displayed state.
func (m *Model) pendingAction(t *tab) string {
	// Held drafts are local and must remain accessible even when disconnected.
	if t != nil && len(t.uncertain) != 0 {
		return pendingInspect
	}
	return m.remotePendingAction(t)
}

func (m *Model) remotePendingAction(t *tab) string {
	if !m.routes || m.conn == nil || t == nil {
		return ""
	}
	if t.creationID != "" && !t.creating {
		return pendingInspect
	}
	for _, o := range t.operations {
		if operationUnknown(t.pendingStatus(o)) {
			return pendingInspect
		}
	}
	if !t.ready || t.session == "" {
		return ""
	}
	for _, o := range t.meta().PendingOperations {
		if operationUnknown(t.pendingStatus(o)) {
			return pendingInspect
		}
	}
	for id := range t.uncertain {
		if t.needsReceipt(id) {
			return pendingInspect
		}
	}
	if t.meta().QueuePaused && t.hasQueuedNext() && !t.meta().Busy && !t.meta().ReadOnly {
		return pendingResume
	}
	return ""
}

func (m *Model) runPendingAction(t *tab) tea.Cmd {
	switch m.pendingAction(t) {
	case pendingInspect:
		return m.reviewPending(t)
	case pendingResume:
		return m.resumePending(t)
	}
	return nil
}

func (m *Model) resumePending(t *tab) tea.Cmd {
	return m.call(request{method: proto.MethodSessionResumePending, session: t.session, tab: t.id}, proto.SessionRef{Session: t.session})
}
