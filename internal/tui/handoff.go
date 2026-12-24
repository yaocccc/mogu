package tui

import (
	"cmp"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
)

const actHandoff = "handoff"

// openHandoffCommand rejects unexpected arguments and preserves the editor on
// refusal, cancellation, or failure; bare /handoff clears only once prepared.
func (m *Model) openHandoffCommand(arg string) tea.Cmd {
	if arg != "" {
		return m.warn(m.tr("/handoff takes no arguments · draft kept", "/handoff 不接受参数 · 草稿已保留"))
	}
	return m.openHandoffPicker()
}

// openHandoffPicker lists other ready backend instances for /handoff; choosing
// one prepares a sanitized draft via session.handoff and fills the New session
// draft without modifying the source session.
func (m *Model) openHandoffPicker() tea.Cmd {
	t := m.cur
	if t == nil {
		return nil
	}
	if m.workspace != nil {
		return m.warn(m.tr("Return to the workspace before preparing a handoff", "请先切回工作区后再准备交接"))
	}
	if t.session == "" {
		return m.warn(m.tr("A draft does not need a handoff; choose the target backend in /model", "草稿无需交接，请直接在 /model 中选择目标后端"))
	}
	if t.handoffing {
		return m.notice(m.tr("Preparing a handoff draft…", "正在准备交接草稿…"))
	}
	if !t.actions().Handoff {
		return m.warn(m.handoffReason(proto.HandoffUnsupported, ""))
	}
	if m.conn == nil {
		return m.warn(m.tr("Not connected to the daemon · request not sent", "未连接 daemon · 请求未发送"))
	}
	if pv := m.previews[t.cwd]; pv != nil {
		return m.showHandoffPicker(t, pv.Routes)
	}
	return m.call(
		request{method: proto.MethodModelsPreview, tab: t.id, cwd: t.cwd, epoch: t.epoch, action: actHandoff, version: t.handoffVersion},
		proto.ModelsPreviewParams{Cwd: t.cwd},
	)
}

func (m *Model) showHandoffPicker(t *tab, routes []proto.ModelRoute) tea.Cmd {
	if t == nil || t != m.cur || t.session == "" || !t.actions().Handoff || t.handoffing {
		return nil
	}
	source := t.meta().Source
	choices := backendChoices(routes, nil)
	available := map[string]proto.ModelRoute{}
	for _, r := range routes {
		if r.Available && r.BackendID != "" && r.BackendID != source {
			if _, ok := available[r.BackendID]; !ok {
				available[r.BackendID] = r
			}
		}
	}
	var opts []option
	for _, b := range choices {
		if b.id == "" || b.id == source {
			continue
		}
		first, ok := available[b.id]
		if !ok {
			continue
		}
		detail := line(first.Model)
		if first.Provider != "" {
			detail = line(first.Provider) + " · " + detail
		}
		opts = append(opts, option{label: b.label, detail: detail, value: b.id})
	}
	if len(opts) == 0 {
		return m.warn(m.handoffReason(proto.HandoffTargetUnavailable, ""))
	}
	p := newPopup(kindList, m.tr("Handoff to another backend", "交接到其他后端"))
	p.tag, p.session, p.hasEdit, p.filter = "handoff", t.session, true, true
	p.edit.Area.Placeholder = m.tr("Filter backends…", "筛选后端…")
	p.options = opts
	id, session, version := t.id, t.session, t.handoffVersion
	p.choose = func(m *Model, o option) tea.Cmd {
		tb := m.byID(id)
		if tb == nil || tb != m.cur || tb.session != session || tb.handoffVersion != version {
			return nil
		}
		return m.requestHandoff(tb, o.value)
	}
	p.help = m.popupConfirmKey() + m.tr(" prepare handoff draft · ", " 准备交接草稿 · ") + m.keyLabel("tui.select.cancel") + m.tr(" close", " 关闭")
	m.push(p)
	return nil
}

func (m *Model) requestHandoff(t *tab, targetBackend string) tea.Cmd {
	if t == nil || t.handoffing {
		return nil
	}
	if m.workspace != nil {
		return m.warn(m.tr("Return to the workspace before preparing a handoff", "请先切回工作区后再准备交接"))
	}
	if t.session == "" {
		return m.warn(m.tr("A draft does not need a handoff; choose the target backend in /model", "草稿无需交接，请直接在 /model 中选择目标后端"))
	}
	if !t.actions().Handoff {
		return m.warn(m.handoffReason(proto.HandoffUnsupported, ""))
	}
	if targetBackend == "" || targetBackend == t.meta().Source {
		return m.warn(m.handoffReason(proto.HandoffTargetUnavailable, ""))
	}
	if m.conn == nil {
		return m.warn(m.tr("Not connected to the daemon · request not sent", "未连接 daemon · 请求未发送"))
	}
	t.handoffVersion++
	t.handoffing = true
	meta := &t.snapshot.Meta
	return m.call(
		request{method: proto.MethodSessionHandoff, session: t.session, tab: t.id, version: t.handoffVersion, logicalID: meta.LogicalID, model: targetBackend},
		proto.SessionHandoffParams{Session: t.session, TargetBackend: targetBackend, Target: t.actionTarget()},
	)
}

func (m *Model) handoffOwner(r request) *tab {
	t := m.byID(r.tab)
	if t == nil || !t.handoffing || t.handoffVersion != r.version || t.session != r.session {
		return nil
	}
	t.handoffing = false
	if r.logicalID != "" && (t.logicalID != r.logicalID || t.meta().LogicalID != r.logicalID) {
		return nil
	}
	return t
}

func (m *Model) handoffTargetRoute(cwd, fallbackCwd, backendID string) (string, string) {
	pv := m.previews[cwd]
	if pv == nil {
		pv = m.previews[fallbackCwd]
	}
	if pv == nil {
		return "", ""
	}
	if pv.DefaultRoute != "" {
		if r, ok := routeByID(pv.Routes, pv.DefaultRoute); ok && r.Available && r.BackendID == backendID {
			return r.RouteID, m.preferredThinking(r)
		}
	}
	for _, r := range pv.Routes {
		if r.Available && r.BackendID == backendID {
			return r.RouteID, m.preferredThinking(r)
		}
	}
	return "", ""
}

func (m *Model) hasDraftInput() bool {
	d := m.newEditor()
	return d != nil && (strings.TrimSpace(d.editor.Value()) != "" || len(d.images) > 0)
}

func (m *Model) applyHandoffDraft(source *tab, v proto.SessionHandoffResult, focus bool) tea.Cmd {
	if m.workspace != nil {
		return m.warn(m.tr("Return to the workspace before preparing a handoff", "请先切回工作区后再准备交接"))
	}
	sourceCwd := ""
	if source != nil {
		sourceCwd = source.cwd
	}
	cwd := cmp.Or(v.Cwd, sourceCwd)
	project := cmp.Or(v.ProjectCwd, cwd)
	var projCmd tea.Cmd
	if project != "" && project != m.opts.Cwd {
		if i := workspaceProject(m.projects, project); i >= 0 {
			m.selected = refOf(m.projects[i])
		}
		projCmd = m.setProject(project)
	}
	nt := m.composer()
	nt.clearImages()
	nt.draftRoute, nt.draftThinking = "", ""
	nt.setDraftTarget(project, cwd)
	nt.handoffBackend = v.TargetBackend
	if route, thinking := m.handoffTargetRoute(cwd, sourceCwd, v.TargetBackend); route != "" {
		nt.draftRoute, nt.draftThinking = route, thinking
	}
	nt.setDraft(v.Text)
	nt.handoffDraft = true
	nt.recall = -1
	if source != nil && m.byID(source.id) == source && strings.TrimSpace(source.editor.Value()) == "/handoff" {
		source.setDraft("")
	}
	var preview tea.Cmd
	if (m.previews[cwd] == nil || nt.draftRoute == "") && m.conn != nil {
		preview = m.requestPreview(cwd)
	}
	if focus {
		m.notice(m.tr("Handoff draft ready · review and send explicitly when ready", "交接草稿已准备 · 请核对后手动发送"))
		return tea.Batch(projCmd, m.activate(nt), preview)
	}
	m.notice(m.tr("Handoff draft ready in New session · open it when ready", "交接草稿已准备在「新会话」中 · 切换后可核对发送"))
	return tea.Batch(projCmd, preview)
}

func (m *Model) handoffReady(r request, v proto.SessionHandoffResult) tea.Cmd {
	t := m.handoffOwner(r)
	if t == nil {
		return nil
	}
	if v.TargetBackend == "" || (r.model != "" && v.TargetBackend != r.model) || strings.TrimSpace(v.Text) == "" {
		return m.warn(m.handoffReason(proto.HandoffUnverified, ""))
	}
	inPlace := m.cur == t
	if !m.hasDraftInput() {
		return m.applyHandoffDraft(t, v, inPlace)
	}
	if !inPlace {
		return m.warn(m.tr("New session already has an unsent draft · handoff not applied", "「新会话」已有未发送草稿 · 未覆盖交接草稿"))
	}
	p := m.confirm(
		t.session,
		m.tr("Overwrite existing draft?", "覆盖现有草稿？"),
		m.tr("New session already has an unsent draft. Replace it with the handoff draft?", "「新会话」已有未发送草稿，是否用交接草稿覆盖？"),
		func(m *Model) tea.Cmd { return m.applyHandoffDraft(t, v, true) },
	)
	p.tag = "handoff-overwrite"
	p.selected = 1
	p.options[0].label = m.tr("Overwrite", "覆盖")
	return nil
}

func (m *Model) handoffFailed(r request, e *proto.Error) {
	if m.handoffOwner(r) == nil {
		return
	}
	switch e.Code {
	case proto.CodeReadOnly:
		m.warn(m.tr("This session is read-only; cannot prepare a handoff now · ", "会话只读，暂时无法准备交接 · ") + e.Message)
	case proto.CodeUnavailable:
		m.fail(m.handoffReason(e.Reason, e.Message))
	default:
		m.fail(m.tr("Handoff failed ("+e.Code+"): ", "准备交接失败（"+e.Code+"）：") + e.Message)
	}
}

func (m *Model) handoffReason(reason, detail string) string {
	switch reason {
	case proto.HandoffUnsupported:
		return m.tr("Handoff is unavailable for this session or no other backend is ready", "当前会话不支持交接，或没有其他就绪的目标后端")
	case proto.HandoffTargetUnavailable:
		return m.tr("The selected target backend is not ready", "所选目标后端当前不可用")
	case proto.HandoffBusy:
		return m.tr("Wait for the current turn to finish before preparing a handoff", "请等待当前轮次完成后再准备交接")
	case proto.HandoffEmpty:
		return m.tr("No exportable conversation history to hand off yet", "当前没有可导出的对话历史")
	case proto.HandoffBudget:
		return m.tr("Required history exceeds the handoff limit; start a new session manually", "必要历史超出交接容量上限，请手动新建会话")
	case proto.HandoffCredentialMaterial:
		return m.tr("Required history may contain sensitive data; start a new session manually", "必要历史可能含敏感信息，请手动新建会话")
	case proto.HandoffUnextractableText:
		return m.tr("Required history has no usable text to export", "必要历史中没有可提取的文本")
	case proto.HandoffUnverified:
		return m.tr("Cannot verify a consistent history snapshot for handoff; reopen and try again", "无法核验一致的历史快照，请重新打开会话后再试")
	case "reconciliation_required":
		return m.tr("Resolve unconfirmed operations before preparing a handoff", "存在未确认的操作结果，请先核对回执后再交接")
	case "identity_pending":
		return m.tr("The session is not saved yet; send a message first", "会话尚未保存，请先发送消息")
	case "stale_binding":
		return m.tr("The session state changed meanwhile; run /handoff again", "会话状态已变化，请重新运行 /handoff")
	case "unlocated_cwd":
		return m.tr("This session has no valid working directory for handoff", "当前会话缺少有效工作目录，无法交接")
	case "cwd_changed":
		return m.tr("The session working directory changed on disk; reopen and verify before handoff", "会话工作目录在磁盘上已变化，请重新打开核验后再交接")
	}
	text := m.tr("Handoff failed: could not prepare a safe history summary", "准备交接失败：无法生成安全的历史摘要")
	if detail != "" {
		text += " · " + detail
	}
	return text
}

func filterSessionRoutes(t *tab, rows []proto.ModelRoute) []proto.ModelRoute {
	if t == nil || (t.session == "" && t.logicalID == "") {
		return rows
	}
	source := t.routeOwner()
	if source == "" || source == "mixed" {
		return nil
	}
	if !slices.ContainsFunc(rows, func(r proto.ModelRoute) bool { return r.BackendID != source }) {
		return rows
	}
	out := make([]proto.ModelRoute, 0, len(rows))
	for _, r := range rows {
		if r.BackendID == source {
			out = append(out, r)
		}
	}
	return out
}
