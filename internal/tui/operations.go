package tui

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"maps"
	"path/filepath"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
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

const actInspectReceipt = "inspect-receipt"

func (m *Model) queryOperation(t *tab, id string, inspect bool) tea.Cmd {
	r := request{method: proto.MethodOperationsGet, tab: t.id, op: id}
	if inspect {
		r.action = actInspectReceipt
	}
	return m.call(r, proto.OperationRef{OperationID: id})
}

func (m *Model) queryOperations(t *tab, inspect bool) tea.Cmd {
	ids := map[string]bool{}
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

func (m *Model) submitStep(t *tab, input *echo) step {
	input.from = t.snapshot.ItemBase + len(t.snapshot.Items)
	input.source = t.logicalID
	if t.meta().Busy {
		input.run = t.runningOperation()
	}
	settings := input.settings
	op := operationID()
	t.sendingOp, input.op = op, op
	maputil.Put(&t.unsent, op, *input)
	maputil.Put(&t.operations, op, proto.OperationStatus{OperationID: op, LogicalID: t.logicalID, RouteID: settings.route, Thinking: settings.thinking, State: "submitting"})
	p := proto.SubmitParams{Speed: settings.speed, Session: t.session, RouteID: settings.route, Thinking: settings.thinking, OperationID: op, Text: input.text, Images: input.wireImages, Handoff: input.handoff}
	return step{request{method: proto.MethodSessionSubmit, session: t.session, tab: t.id, draft: input.draft, op: op}, p}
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
	return operationUnknown(s) || s.State == "send_attempting" || s.State == "submitting" || s.State == "registered"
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

// Copy the displayed generation: the command may run after another patch.
func (t *tab) stopEpoch() *uint64 {
	if epoch := t.meta().BindingEpoch; epoch != 0 {
		return &epoch
	}
	return nil
}

func isActiveRunState(state string) bool {
	return state == "accepted" || state == "send_attempting"
}

func (t *tab) runningOperation() string {
	states := make(map[string]proto.OperationStatus)
	for _, s := range t.meta().PendingOperations {
		states[s.OperationID] = t.pendingStatus(s)
	}
	for id, local := range t.operations {
		local = t.pendingStatus(local)
		if s, ok := states[id]; ok && (s.State != local.State || s.Reason != local.Reason) {
			if s.Seq == 0 || local.Seq == 0 || s.Seq == local.Seq {
				if isActiveRunState(s.State) != isActiveRunState(local.State) {
					return "" // Conflicting receipts with no ordering evidence.
				}
				if operationUnknown(s) && !operationUnknown(local) {
					continue // Never let an unordered local status erase terminal_unknown.
				}
			} else if s.Seq > local.Seq {
				continue
			}
		}
		states[id] = local
	}
	hasAccepted := false
	for _, s := range states {
		if (s.LogicalID == "" || s.LogicalID == t.logicalID) && s.State == "accepted" {
			hasAccepted = true
			break
		}
	}
	var running proto.OperationStatus
	for id, s := range states {
		if s.LogicalID != "" && s.LogicalID != t.logicalID {
			continue
		}
		if s.State == "send_attempting" && hasAccepted {
			continue
		}
		if isActiveRunState(s.State) {
			if running.OperationID != "" || id == "" {
				return ""
			}
			running = s
			running.OperationID = id
		}
	}
	if running.State == "accepted" && running.Reason == "terminal_unknown" {
		return ""
	}
	return running.OperationID
}

const maxLatestOperations = 128

func (t *tab) rememberStatus(s proto.OperationStatus) {
	if s.Seq != 0 || s.State == "acknowledged" {
		maputil.Put(&t.latest, s.OperationID, s)
		t.pruneLatest(s.OperationID)
	} else {
		delete(t.latest, s.OperationID)
	}
}

// Keep recent sequence high-water marks while preventing unbounded growth on
// long-lived tabs. Never evict active, pending, or uncertain operations.
func (t *tab) pruneLatest(keep string) {
	if len(t.latest) <= maxLatestOperations {
		return
	}
	pending := make(map[string]bool, len(t.meta().PendingOperations))
	for _, op := range t.meta().PendingOperations {
		pending[op.OperationID] = true
	}
	var settled []proto.OperationStatus
	for id, op := range t.latest {
		if id == keep || id == t.sendingOp || pending[id] {
			continue
		}
		if _, ok := t.operations[id]; ok {
			continue
		}
		if _, ok := t.unsent[id]; ok {
			continue
		}
		if _, ok := t.uncertain[id]; ok {
			continue
		}
		if operationOutstanding(op) {
			continue
		}
		settled = append(settled, op)
	}
	if len(settled) == 0 {
		return
	}
	slices.SortFunc(settled, func(a, b proto.OperationStatus) int {
		return cmp.Or(cmp.Compare(a.Seq, b.Seq), cmp.Compare(a.OperationID, b.OperationID))
	})
	drop := len(t.latest) - maxLatestOperations/2
	for _, op := range settled[:min(drop, len(settled))] {
		delete(t.latest, op.OperationID)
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
		t.sending, t.sendingOp, t.dirty = false, "", true
	}
	for id := range t.operations {
		if pending[id] || id == t.sendingOp {
			continue
		}
		delete(t.operations, id)
		// Absence settles the pending UI, not the delivery outcome. A
		// delayed terminal receipt can still return a held draft once.
		_, held := t.unsent[id]
		_, uncertain := t.uncertain[id]
		if held || uncertain {
			cmds = append(cmds, m.queryOperation(t, id, false))
		}
	}
	t.removeEchoes(func(e *echo) bool {
		if e.run != "" && (!pending[e.run] || !t.meta().Busy) {
			return t.endEchoRun(e)
		}
		return e.run == "" && e.op != "" && t.operations[e.op].State == ""
	})
	return tea.Batch(cmds...)
}

// An injection can complete ahead of its native row. When its run ends,
// retire it, but let a still-outstanding prompt continue on its own.
func (t *tab) endEchoRun(e *echo) bool {
	e.run = ""
	return t.operations[e.op].State == ""
}

var unsentReasons = map[string]text{
	"settings_unconfirmed":  {"Could not confirm the model or thinking level. Check your selection and send again.", "无法确认模型或思考档位，请核对后重新发送。"},
	"unsupported_thinking":  {"The selected model does not support this thinking level. Choose another in /model.", "当前模型不支持所选思考档位，请在 /model 中重选。"},
	"unsupported_speed":     {"This model no longer supports the chosen speed.", "当前模型已不支持所选速度。"},
	"active_route_mismatch": {"The active turn changed before delivery.", "送达前，当前轮次已改变。"},
	"unsupported_images":    {"Choose a model that accepts images or remove the attachments.", "请选择支持图片的模型，或移除图片附件。"},
	"handoff_required":      {"This session belongs to another backend. Use /handoff to prepare a new draft on another backend.", "该会话归属其他后端。请使用 /handoff 为其他后端准备新草稿。"},
}

func (m *Model) unsentWarning(t *tab, reason string) string {
	if t != nil && (reason == "unsupported_thinking" || reason == "unsupported_speed") {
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

// A delayed receipt belongs to the submitting tab even after a rebind.
func (t *tab) ownsInput(s proto.OperationStatus) bool {
	return s.LogicalID != "" && (t.unsent[s.OperationID].source == s.LogicalID || t.uncertain[s.OperationID].source == s.LogicalID)
}

func (t *tab) matchesOperation(s proto.OperationStatus) bool {
	return t.logicalID == s.LogicalID || t.ownsInput(s)
}

func (m *Model) operationUpdate(t *tab, s proto.OperationStatus) tea.Cmd {
	if t == nil || s.OperationID == "" || !t.matchesOperation(s) || t.orderedStatus(s).Seq != s.Seq {
		return nil
	}
	t.rememberStatus(s)
	t.removeEchoes(func(e *echo) bool {
		if e.run == s.OperationID && !isActiveRunState(s.State) {
			return t.endEchoRun(e)
		}
		if e.op != s.OperationID || s.State == "registered" || s.State == "send_attempting" {
			return false
		}
		if s.State == "accepted" || s.State == "completed" && e.run != "" {
			if !e.accepted {
				e.accepted, t.dirty = true, true
			}
			return false
		}
		return true
	})
	if s.State == "accepted" {
		t.settleEcho()
	}
	_, tracked := t.operations[s.OperationID]
	body, held := t.unsent[s.OperationID]
	saved, uncertain := t.uncertain[s.OperationID]
	if !tracked && !held && !uncertain {
		return nil
	}
	switch s.State {
	case "failed", "interrupted_unsent", "completed", "acknowledged":
		delete(t.operations, s.OperationID)
		if t.sendingOp == s.OperationID {
			// Retire editor ownership independently of the transcript echo.
			t.sending, t.sendingOp, t.dirty = false, "", true
		}
		if s.NotDelivered && (s.State == "failed" || s.State == "interrupted_unsent") && (held || uncertain) {
			if uncertain {
				body = saved
			}
			t.restoreInput(body.draft, body.images, body.handoff)
			m.warn(m.unsentWarning(t, s.Reason))
		}
	default:
		if tracked {
			t.operations[s.OperationID] = s
		}
		if s.State == "unknown" {
			m.holdOperation(t, s.OperationID)
		}
		if s.State != "accepted" {
			return nil
		}
	}
	// Acceptance and terminal receipts retire the only restorable copy.
	delete(t.unsent, s.OperationID)
	delete(t.uncertain, s.OperationID)
	return nil
}

func (m *Model) turnSettings(t *tab) turnSettings {
	// An active send uses the running turn, not the next turn's preferences.
	if meta := t.meta(); t.session != "" && meta.Busy && meta.ActiveRoute != "" {
		return turnSettings{route: meta.ActiveRoute, backend: t.routeOwner(), thinking: meta.ActiveThinking, active: true}
	}
	r, level := m.nextRoute(t)
	if t.session == "" && t.draftThinking != "" {
		level = t.draftThinking
	}
	return turnSettings{route: r.RouteID, backend: r.BackendID, thinking: level, speed: m.preferredSpeed(r)}
}

func (m *Model) checkRouteSend(t *tab, settings turnSettings, images []view.Image) bool {
	if t.meta().Availability != "" && t.meta().Availability != "available" {
		m.warn(m.tr("Session unavailable or unresolved · draft kept", "会话不可用或结果待核实 · 草稿已保留"))
		return false
	}
	r, known := routeByID(m.catalogRows(t), settings.route)
	owner := t.routeOwner()
	wrongOwner := t.session != "" && (owner == "" || owner == "mixed" || owner != settings.backend)
	if settings.route != "" && (wrongOwner || known && settings.backend != r.BackendID) {
		m.warn(m.tr("Route does not match session owner · draft kept", "路由与会话所属后端不符 · 草稿已保留"))
		return false
	}
	ready := m.routeCatalogReady(t)
	if settings.route != "" && settings.backend != "" {
		// Text on a running turn does not depend on a fresh model catalog.
		if len(images) == 0 && settings.active {
			return true
		}
		if !settings.active && known && (settings.thinking != "" && !slices.Contains(r.Thinking, settings.thinking) || settings.speed != "" && !slices.Contains(r.Speeds, settings.speed)) {
			m.warn(m.tr("Choose supported settings in /model · draft kept", "请在 /model 选择支持的档位 · 草稿已保留"))
			return false
		}
	} else {
		r = proto.ModelRoute{}
	}
	if !r.Available || len(images) > 0 && !r.Images {
		switch {
		case !ready && (t.footer.loading || t.footer.previewing):
			m.warn(m.tr("Loading models · draft kept, try again shortly", "正在加载模型 · 草稿已保留，请稍后重试"))
		case !ready:
			m.warn(m.tr("Load models in /model and retry · draft kept", "请在 /model 加载模型后重试 · 草稿已保留"))
		case !m.hasUsableRoutes(t):
			m.warn(m.noModelsHint() + m.tr(" · draft kept", " · 草稿已保留"))
		case t.handoffBackend != "" && !r.Available:
			m.warn(m.tr("Handoff target backend unavailable · choose a model in /model · draft kept", "交接目标后端当前不可用 · 请在 /model 中重新选择模型 · 草稿已保留"))
		case len(images) == 0:
			m.warn(m.tr("Choose a model in /model before sending · draft kept", "发送前请在 /model 中选择模型 · 草稿已保留"))
		default:
			m.warn(m.tr("Select an available route supporting this input in /model · draft kept", "请在 /model 选择支持此输入的可用路由 · 草稿已保留"))
		}
		return false
	}
	return true
}

const pendingInspect = "inspect"

func (t *tab) needsReceipt(id string) bool {
	o, ok := t.latest[id]
	if !ok {
		o = t.operations[id]
	}
	return o.State == "" || operationOutstanding(o)
}

func (m *Model) canReviewReceipts(t *tab) bool {
	if m.conn == nil || t == nil {
		return false
	}
	for _, o := range t.operations {
		if operationUnknown(t.pendingStatus(o)) {
			return true
		}
	}
	for id := range t.uncertain {
		if t.needsReceipt(id) {
			return true
		}
	}
	if t.ready && t.session != "" {
		for _, o := range t.meta().PendingOperations {
			if operationUnknown(t.pendingStatus(o)) {
				return true
			}
		}
	}
	return false
}

// Include unresolved receipts from other clients as well as this tab's own
// operations. A newer local reply can supersede the last snapshot.
func (t *tab) unresolvedIDs() map[string]bool {
	ids := map[string]bool{}
	for id := range t.uncertain {
		if operationUnknown(t.latest[id]) {
			ids[id] = true
		}
	}
	for _, o := range t.meta().PendingOperations {
		if operationUnknown(t.pendingStatus(o)) {
			ids[o.OperationID] = true
		}
	}
	for id, o := range t.operations {
		if operationUnknown(t.pendingStatus(o)) {
			ids[id] = true
		} else {
			delete(ids, id)
		}
	}
	return ids
}

func (m *Model) reviewPending(t *tab) tea.Cmd {
	p := newPopup(kindList, m.tr("Review receipts", "核对回执"))
	p.session = t.session
	p.options = append(p.options, option{value: pendingInspect, label: m.tr("Check unconfirmed receipts", "查询未决回执")})
	for _, id := range slices.Sorted(maps.Keys(t.unresolvedIDs())) {
		p.options = append(p.options, option{value: "acknowledge", data: id, label: m.tr("Acknowledge uncertainty…", "确认知悉不确定结果…"), detail: line(id)})
	}
	if len(p.options) == 1 {
		return m.queryOperations(t, true)
	}
	gen := m.generation
	current := func() bool { return m.cur == t && t.session == p.session && m.generation == gen }
	p.choose = func(m *Model, o option) tea.Cmd {
		if !current() || !m.canReviewReceipts(t) {
			return nil
		}
		switch o.value {
		case pendingInspect:
			return m.queryOperations(t, true)
		case "acknowledge":
			id := o.data.(string)
			if !t.unresolvedIDs()[id] {
				return nil
			}
			message := line(id) + "\n" + m.tr("No resend. Writing resumes after the native history tail is verified.", "不会重发；写入在原生历史尾部通过核验后恢复。")
			confirm := m.confirm(t.session, m.tr("Acknowledge uncertainty", "确认知悉不确定结果"), message, func(m *Model) tea.Cmd {
				if !current() || !m.canReviewReceipts(t) || !t.unresolvedIDs()[id] {
					return nil
				}
				r := request{method: proto.MethodOperationsAcknowledge, tab: t.id, op: id}
				return m.call(r, proto.OperationRef{OperationID: id})
			})
			confirm.selected = 1 // Default to Cancel.
		}
		return nil
	}
	m.push(p)
	return nil
}

// Retain the body only for reconciliation, never for manual retrieval.
func (m *Model) holdOperation(t *tab, id string) {
	if body, ok := t.unsent[id]; ok {
		delete(t.unsent, id)
		maputil.Put(&t.uncertain, id, body)
		m.warn(m.tr("Input outcome unknown · not resent · ", "输入结果未知 · 未自动重发 · ") + m.keyLabel("mogu.session.pending") + " · " + line(id))
	}
}

// Detaching a handle loses the reply, not necessarily the write. A routed
// send owns its body by ID even if its optimistic echo has been retired.
func (m *Model) detachInput(t *tab) {
	m.clearSummary(t)
	m.dismissPluginPanel(t)
	switch {
	case t.sendingOp != "":
		m.holdOperation(t, t.sendingOp)
	case t.creating || t.sending:
		// Create/subscription, before building the submit step.
		if e := t.setupInput(); e != nil {
			t.restoreInput(e.draft, e.images, e.handoff)
		}
		if t.creating {
			m.releaseCreation(t)
		}
	}
	for id := range t.unsent {
		if t.operations[id].State == "send_attempting" {
			m.holdOperation(t, id)
		}
	}
	t.sending, t.creating, t.sendingOp, t.echoes = false, false, "", nil
}
