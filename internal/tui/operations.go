package tui

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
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
	input.source = t.logicalID
	if t.meta().Busy {
		input.run = t.runningOperation()
	}
	settings := input.settings
	op := operationID()
	t.sendingOp, input.op = op, op
	maputil.Put(&t.unsent, op, *input)
	t.submitOrder++
	maputil.Put(&t.awaitingOutcome, op, t.submitOrder)
	maputil.Put(&t.operations, op, proto.OperationStatus{OperationID: op, LogicalID: t.logicalID, RouteID: settings.route, Thinking: settings.thinking, State: "submitting"})
	p := proto.SubmitParams{Speed: settings.speed, Session: t.session, RouteID: settings.route, Thinking: settings.thinking, OperationID: op, Text: input.text, Images: input.wireImages, Handoff: input.handoff}
	return step{request{method: proto.MethodSessionSubmit, session: t.session, tab: t.id, draft: input.draft, op: op}, p}
}

func (t *tab) savedInput(id string) (echo, bool) {
	body, ok := t.unsent[id]
	if !ok {
		body, ok = t.uncertain[id]
	}
	return body, ok
}

// A definitive refusal, whether a submit error or a later receipt, owns
// its original input exactly once. An older uncertainty cannot undo it.
func (t *tab) restoreRejectedInput(id string) bool {
	body, ok := t.savedInput(id)
	if ok {
		t.restoredOrder = max(t.restoredOrder, t.awaitingOutcome[id])
		t.restoreInput(body.draft, body.images, body.handoff)
		delete(t.unsent, id)
		delete(t.uncertain, id)
		delete(t.operations, id)
		delete(t.awaitingOutcome, id)
	}
	return ok
}

// Only a live send can announce uncertainty. An acceptance may later
// lose its turn result; neither reading a receipt nor reopening arms it.
func (m *Model) unknownInput(t *tab, id string, delivered bool) {
	order := t.awaitingOutcome[id]
	if order == 0 {
		return
	}
	delete(t.awaitingOutcome, id)
	if body, held := t.savedInput(id); held && !delivered {
		if order < t.restoredOrder {
			return
		}
		t.restoredOrder = order
		// Keep the receipt copy independent of edits to the restored draft.
		t.restoreInput(body.draft, slices.Clone(body.images), body.handoff)
		m.warn(m.tr("Delivery unknown · draft restored · not resent", "送达情况未知 · 草稿已恢复 · 未自动重发"))
		return
	}
	m.warn(m.tr("Turn outcome unknown · not resent", "轮次结果未知 · 未自动重发"))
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

// PendingOperations belongs to the last meta frame. An acknowledgement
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
		if (s.LogicalID == "" || s.LogicalID == t.logicalID) && s.State == "accepted" && !operationUnknown(s) {
			hasAccepted = true
			break
		}
	}
	var running proto.OperationStatus
	for id, s := range states {
		if s.LogicalID != "" && s.LogicalID != t.logicalID {
			continue
		}
		if operationUnknown(s) || s.State == "send_attempting" && hasAccepted {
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
	return running.OperationID
}

const maxLatestOperations = 128

func (t *tab) rememberStatus(s proto.OperationStatus) {
	// Keep live acceptances until a terminal event or normal receipt eviction:
	// replacement meta can drop membership before the turn result arrives.
	if s.Seq != 0 || s.State == "acknowledged" || s.State == "accepted" && t.awaitingOutcome[s.OperationID] != 0 {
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
		delete(t.awaitingOutcome, op.OperationID)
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
	"not_accepted":            {"Input was not accepted.", "输入未被接受。"},
	"writer_busy":             {"The backend is busy.", "后端正忙。"},
	"writer_unavailable":      {"The backend is unavailable.", "后端不可用。"},
	"daemon_restarted":        {"The daemon restarted.", "服务已重启。"},
	"reconciliation_required": {"The write could not be verified.", "尚无法核验写入状态。"},
	"settings_unconfirmed":    {"Could not confirm the model or thinking level. Check your selection and send again.", "无法确认模型或思考档位，请核对后重新发送。"},
	"unsupported_thinking":    {"The selected model does not support this thinking level. Choose another in /model.", "当前模型不支持所选思考档位，请在 /model 中重选。"},
	"unsupported_speed":       {"This model no longer supports the chosen speed.", "当前模型已不支持所选速度。"},
	"active_route_mismatch":   {"The active turn changed before delivery.", "送达前，当前轮次已改变。"},
	"unsupported_images":      {"Choose a model that accepts images or remove the attachments.", "请选择支持图片的模型，或移除图片附件。"},
	"handoff_required":        {"This session belongs to another backend. Use /handoff to prepare a new draft on another backend.", "该会话归属其他后端。请使用 /handoff 为其他后端准备新草稿。"},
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
	return cmp.Or(line(reason), m.tr("No reason provided.", "未提供失败原因。"))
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
	if s.State == "failed" && s.Reason == "interrupted" && !s.NotDelivered && t.latest[s.OperationID].State != "failed" {
		m.warn(m.tr("Turn interrupted (input delivered, not resent)", "轮次被中断（输入已送达，未重发）"))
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
	_, held := t.savedInput(s.OperationID)
	if !tracked && !held && t.awaitingOutcome[s.OperationID] == 0 {
		return nil
	}
	// A lookup can be the first evidence after a missing event. Only a
	// locally submitted operation arms a notice, regardless of the source.
	if operationUnknown(s) || s.State == "acknowledged" {
		m.unknownInput(t, s.OperationID, s.State == "accepted" || s.Reason == "terminal_unknown")
	}
	switch s.State {
	case "failed", "interrupted_unsent", "completed", "acknowledged":
		if t.sendingOp == s.OperationID {
			// Retire editor ownership independently of the transcript echo.
			t.sending, t.sendingOp, t.dirty = false, "", true
		}
		if s.NotDelivered && (s.State == "failed" || s.State == "interrupted_unsent") && t.restoreRejectedInput(s.OperationID) {
			m.warn(m.unsentWarning(t, s.Reason))
			return nil
		}
		delete(t.awaitingOutcome, s.OperationID)
		delete(t.operations, s.OperationID)
	default:
		if tracked {
			t.operations[s.OperationID] = s
		}
		if s.State == "unknown" {
			t.holdReceipt(s.OperationID)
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

// Keep the original for a possible late refusal, even after draft recovery.
func (t *tab) holdReceipt(id string) {
	if body, fresh := t.unsent[id]; fresh {
		delete(t.unsent, id)
		maputil.Put(&t.uncertain, id, body)
	}
}

func (m *Model) holdOperation(t *tab, id string) {
	t.holdReceipt(id)
	if _, held := t.uncertain[id]; held {
		m.unknownInput(t, id, false)
	}
}

// Detaching loses replies, not necessarily writes. Keep all affected
// bodies for late refusals, but restore at most one draft. Native echoes
// can already be gone and receipt order need not match submission order.
func (m *Model) detachInput(t *tab, permanent bool) {
	m.clearSummary(t)
	m.dismissPluginPanel(t)
	restore := t.sendingOp
	for id := range t.unsent {
		if permanent || id == t.sendingOp || t.operations[id].State == "send_attempting" {
			t.holdReceipt(id)
			if t.sendingOp == "" && t.awaitingOutcome[id] > t.awaitingOutcome[restore] {
				restore = id
			}
		}
	}
	if t.sendingOp == "" && (t.creating || t.sending) {
		// Create/subscription owns the editor before the submit step.
		if e := t.setupInput(); e != nil {
			t.restoreInput(e.draft, e.images, e.handoff)
			restore = ""
		}
		if t.creating {
			m.releaseCreation(t)
		}
	}
	for id := range t.uncertain {
		if id != restore {
			delete(t.awaitingOutcome, id)
		}
	}
	if _, held := t.uncertain[restore]; held {
		m.unknownInput(t, restore, false)
	}
	t.sending, t.creating, t.sendingOp, t.echoes = false, false, "", nil
}
