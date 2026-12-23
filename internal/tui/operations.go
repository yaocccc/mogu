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
	p.LocalRoute = true
	_, p.Thinking = m.selectedRoute(t)
	return step{request{method: proto.MethodSessionSubmit, session: t.session, tab: t.id, draft: draft, op: op}, p}
}
func inputRejectedBeforeWrite(e *proto.Error) bool {
	if e.Code == proto.CodeUnavailable {
		switch e.Reason {
		case "history_checkpoint_unverified", "logical_session_required",
			"unverified_identity", "not_primary_store", "cwd_changed", "read_only":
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

func (t *tab) queuedNextOperations() []proto.OperationStatus {
	var out []proto.OperationStatus
	for _, op := range t.meta().PendingOperations {
		op = t.pendingStatus(op)
		if op.State != "queued" || op.LogicalID != "" && !t.matchesOperation(op) {
			continue
		}
		out = append(out, op)
	}
	return out
}

func (t *tab) hasQueuedNext() bool {
	return len(t.queuedNextOperations()) > 0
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
		if id == keep || id == t.sendingOp || id == t.switchOp || id == t.creationID || pending[id] {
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
	if reason == "unsupported_thinking" && t != nil {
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
	if s.TargetLogicalID == "" || s.TargetLogicalID == s.LogicalID {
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
		// A backend can require an approval before acknowledging the first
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
	return t.ready && t.logicalID != "" && s.SelectedRoute == "" && s.Availability == "available"
}

// needsNextTurn reports whether this tab's effective route or thinking choice
// differs from the active turn's configuration, matching Web's needsNextTurn.
func (t *tab) needsNextTurn() bool {
	s := t.meta()
	if s.SelectedRoute != "" && s.SelectedRoute != s.ActiveRoute {
		return true
	}
	return t.localRoute != "" && t.localThinking != t.snapshot.Meta.SelectedThinking
}

func routedIntent(t *tab, follow bool) string {
	s := t.meta()
	// Advertised steering and follow-up capabilities concern the active
	// selection only. A different route or effort must wait its turn.
	if t.needsNextTurn() {
		return "next"
	}
	if follow {
		if slices.Contains(s.Intents, "followUp") {
			return "followUp"
		}
		if s.Intents == nil || slices.Contains(s.Intents, "next") {
			return "next"
		}
		return ""
	}
	if !s.Busy {
		if s.Intents == nil || slices.Contains(s.Intents, "next") {
			return "next"
		}
		return ""
	}
	// While running, share Web's priority order: steer -> next -> followUp.
	if s.Intents == nil {
		return "next"
	}
	for _, candidate := range []string{"steer", "next", "followUp"} {
		if slices.Contains(s.Intents, candidate) {
			return candidate
		}
	}
	return ""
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
	// Validate the effective effort, including a staged live selection while
	// only preview data is available. Don't silently create a new session at
	// a different effort if the preview withdrew the user's choice.
	r, level := m.selectedRoute(t)
	if t.session == "" && t.draftThinking != "" {
		level = t.draftThinking
	}
	if level != "" && (r.RouteID != "" || t.localRoute != "") && !slices.Contains(r.Thinking, level) {
		m.warn(m.tr("Choose a supported thinking level in /model · draft kept", "请在 /model 选择支持的思考档位 · 草稿已保留"))
		return false
	}
	// The directory describes choices and capabilities, not write permission
	// for plain text on an already selected route.
	if t.session != "" && t.meta().SelectedRoute != "" && len(images) == 0 {
		return true
	}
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
	if queued := t.queuedNextOperations(); len(queued) > 0 {
		o := queued[0]
		return m.call(request{method: proto.MethodSessionCancelPending, session: t.session, tab: t.id, op: o.OperationID}, proto.OperationRef{Session: t.session, OperationID: o.OperationID})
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
	if m.conn == nil || t == nil {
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

// Include unresolved receipts from other clients as well as this tab's own
// operations. A newer local reply can supersede the last snapshot.
func (t *tab) unresolvedIDs() map[string]bool {
	ids := map[string]bool{}
	if t.creationID != "" && t.creationState == "create_unknown" {
		ids[t.creationID] = true
	}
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
	p := newPopup(kindList, m.tr("Review pending input", "处理未决输入"))
	p.session = t.session
	remote := m.remotePendingAction(t)
	switch remote {
	case pendingInspect:
		p.options = append(p.options, option{value: pendingInspect, label: m.tr("Check unconfirmed receipts", "查询未决回执")})
	case pendingResume:
		p.options = append(p.options, option{value: pendingResume, label: m.tr("Resume unsent queue", "继续未发送队列")})
	}
	for _, id := range slices.Sorted(maps.Keys(t.uncertain)) {
		p.options = append(p.options, option{value: "retrieve", data: id, label: m.tr("Retrieve input without sending", "取回输入，不发送"), detail: line(id)})
	}
	if remote == pendingInspect {
		for _, id := range slices.Sorted(maps.Keys(t.unresolvedIDs())) {
			p.options = append(p.options, option{value: "acknowledge", data: id, label: m.tr("Acknowledge uncertainty…", "确认知悉不确定结果…"), detail: line(id)})
		}
		if len(p.options) == 1 {
			return m.queryOperations(t, true)
		}
	}
	gen := m.generation
	current := func() bool { return m.cur == t && t.session == p.session && m.generation == gen }
	p.choose = func(m *Model, o option) tea.Cmd {
		if !current() {
			return nil
		}
		if o.value == "retrieve" {
			return m.recoverInput(t, o.data.(string))
		}
		if m.remotePendingAction(t) != remote {
			return nil
		}
		switch o.value {
		case pendingInspect:
			return m.queryOperations(t, true)
		case pendingResume:
			return m.resumePending(t)
		case "acknowledge":
			id := o.data.(string)
			if !t.unresolvedIDs()[id] {
				return nil
			}
			message := line(id) + "\n" + m.tr("No resend. Writing resumes after the native history tail is verified.", "不会重发；写入在原生历史尾部通过核验后恢复。")
			confirm := m.confirm(t.session, m.tr("Acknowledge uncertainty", "确认知悉不确定结果"), message, func(m *Model) tea.Cmd {
				if !current() || m.remotePendingAction(t) != pendingInspect || !t.unresolvedIDs()[id] {
					return nil
				}
				r := request{method: proto.MethodOperationsAcknowledge, tab: t.id, op: id}
				if id == t.creationID {
					r.action = actCreateCheck
				}
				return m.call(r, proto.OperationRef{OperationID: id})
			})
			confirm.selected = 1 // Default to Cancel.
		}
		return nil
	}
	m.push(p)
	return nil
}

// Keep the original text and attachments out of the composer until the
// user explicitly retrieves them, or a receipt proves they weren't sent.
func (m *Model) holdInput(t *tab, id string, body echo) {
	maputil.Put(&t.uncertain, id, body)
	m.warn(m.tr("Input outcome unknown · not resent · ", "输入结果未知 · 未自动重发 · ") + m.keyLabel("mogu.session.pending") + " · " + line(id))
}

func (m *Model) holdOperation(t *tab, id string) {
	if body, ok := t.unsent[id]; ok {
		delete(t.unsent, id)
		m.holdInput(t, id, body)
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
		// Create/selection/subscription, before building the submit step.
		if t.echo != nil {
			t.restoreDraft(t.echo.draft, t.echo.images)
		}
	}
	for id := range t.unsent {
		if t.operations[id].State == "send_attempting" {
			m.holdOperation(t, id)
		}
	}
	t.sending, t.creating, t.sendingOp, t.echo = false, false, "", nil
}

func (m *Model) recoverInput(t *tab, id string) tea.Cmd {
	body, ok := t.uncertain[id]
	if !ok {
		return m.warn(m.tr("Input no longer pending", "输入已不再待处理"))
	}
	if t.editor.Value() != "" || len(t.images) != 0 || t.pasting > 0 {
		return m.warn(m.tr("Save or clear the current draft before retrieving input", "请先保存或清空当前草稿，再取回输入"))
	}
	delete(t.uncertain, id)
	t.restoreDraft(body.draft, body.images)
	return m.warn(m.tr("Input retrieved, not sent · check delivery before sending", "输入已取回，未发送 · 再次发送前请核对是否已送达"))
}
