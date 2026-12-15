package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// failed handles a daemon error response.
func (m *Model) failed(r request, t *tab, e *proto.Error) tea.Cmd {
	if (r.method == proto.MethodSessionAbort || r.method == proto.MethodSessionClose) && e.Code == proto.CodeUnavailable && (e.Reason == "stale_binding" || e.Reason == "stale_operation") {
		return m.warn(m.tr("Run changed; nothing was stopped", "运行已变化，未停止任何内容"))
	}
	if r.method == proto.MethodClientEnableFeatures {
		m.warn(m.tr("Feature negotiation failed; reconnecting", "能力协商失败，正在重连"))
		return m.disconnected()
	}
	if t != nil && r.method == proto.MethodSessionNew && r.op == t.creationID && (commonAdmissionRefusal(e) || e.Code == proto.CodeUnavailable && e.Reason == "reconciliation_required") {
		t.creationID, t.creationState = "", ""
	}
	if t != nil && r.method == proto.MethodSessionSubmit && inputRejectedBeforeWrite(e) {
		delete(t.operations, r.op)
	}
	lost := t != nil && e.Code == proto.CodeNotFound && r.session != "" && t.session == r.session
	switch {
	case r.method == proto.MethodSessionHistory || r.method == proto.MethodSessionItemChunk:
		if m.historyOwner(r, t) {
			t.deferred.cancelRead()
			if e.Code == proto.CodeConflict && t.deferred.attempts < maxDeferredAttempts {
				t.deferred.due = time.Now().Add(deferredQuiet)
			} else {
				t.failHistoryTarget()
			}
		}
	case r.method == proto.MethodOperationsGet:
		// A lookup failure says nothing about delivery or permission to
		// submit new input. Keep held text separate from the current draft.
		if t != nil && t.creationID == r.op {
			m.notifyCreation(t, levelWarning, m.tr("Creation receipt unavailable · ", "创建回执查询失败 · ")+m.creationUnconfirmed())
			break
		}
		if t != nil && t.operations[r.op].State == "" {
			m.holdOperation(t, r.op)
		}
		if r.action == actInspectReceipt {
			m.warn(m.tr("Receipt unavailable · ", "回执不可用 · ") + line(r.op) + ": " + line(e.Message))
		}
	case r.method == proto.MethodOperationsAcknowledge && t != nil && t.creationID == r.op:
		return m.notifyCreation(t, levelError, m.tr("Acknowledgement failed · ", "确认知悉失败 · ")+m.creationUnconfirmed())
	case r.action == actWorker:
		// The page explains it; not_found is about the recording, not the tab.
		m.workerFailed(r, e)
	case r.action == actFork:
		// A refused fork leaves the source tab alone, whatever the code.
		m.forkFailed(r, e)
	case r.action == "bind-first" || r.method == proto.MethodSessionSubmit || r.method == proto.MethodSessionPrompt || r.method == proto.MethodSessionNew ||
		(t != nil && (r.action == actApplyStaged || (r.action == actCreate && r.method == proto.MethodSessionSubscribe))):
		return m.sendFailed(r, t, e, lost)
	case r.method == proto.MethodSessionDialog:
		if e.Code != proto.CodeNotFound { // otherwise answered elsewhere or expired
			delete(m.answered, dialogKey(r.session, r.file))
			m.fail(m.tr("Reply failed: ", "应答失败：") + e.Message)
		}
		m.syncDialogs()
	case r.method == proto.MethodSessionUnsubscribe, r.method == proto.MethodSessionClose:
		// Best-effort release.
	case r.method == proto.MethodSessionSubscribe && e.Code == proto.CodeNotFound:
		if t != nil {
			return m.lost(t) // a reclaimed cold handle or a restarted daemon
		}
	case r.method == proto.MethodSessionOpen:
		if r.action == actCreateCheck {
			if t != nil {
				m.notifyCreation(t, levelWarning, m.tr("Session created · could not reopen · draft kept, not sent", "会话已创建 · 重新打开失败，草稿已保留，未发送"))
			}
			return nil
		}
		if t != nil && r.logicalID != "" {
			m.warn(m.tr("Session unavailable · tab and draft retained", "会话不可用 · 已保留标签和草稿"))
			return m.releasePrevious(t)
		}
		if t != nil && e.Code == proto.CodeNotFound && t.session == "" {
			m.warn(m.tr("Session file no longer exists · ", "会话文件已不存在 · ") + e.Message)
			t.file = ""
			return m.closedByDaemon(t)
		}
		return m.fail(m.tr("Opening the session failed ("+e.Code+"): ", "打开会话失败（"+e.Code+"）：") + e.Message)
	case r.action == actArchivedEdit && r.method == proto.MethodSessionsRestore:
		m.warn(m.tr("Restore failed: ", "恢复失败：") + line(e.Message))
		return tea.Batch(m.refreshLater(), m.refreshResume())
	case r.method == proto.MethodSessionsDelete && (r.action == actArchivedEdit || r.deleteAll && (e.Code == proto.CodeUnavailable || e.Code == proto.CodeBackend)):
		return m.permanentDeleteFailed(r, e)
	case r.method == proto.MethodSessionsDelete && e.Code == proto.CodeUnavailable && e.Reason == "hide_only":
		return m.warn(m.tr("This session can only be archived", "该会话只能归档"))
	case r.method == proto.MethodSessionsDelete && e.Reason == "logical_session_required" && m.logical:
		if r.logicalID == "" {
			m.warn(m.tr("Refreshing the list; select the session again", "正在刷新列表，请重新选择会话"))
			return m.history()
		}
		return m.confirmArchive(r.logicalID, r.tab, m.tr("This session cannot be permanently deleted. Archive it and keep its native history?", "无法永久删除此会话，仅归档并保留原生历史？"))
	case r.method == proto.MethodSessionsDelete && r.file != "" && e.Code == proto.CodeBusy && !r.force:
		tg := target{tabID: r.tab, logicalID: r.logicalID, session: r.session, file: r.file}
		m.confirm("", m.tr("Session is running", "会话正在运行"), m.tr("Deleting stops the running task first. Force delete?", "删除会先中止正在运行的任务。确定强制删除？"), func(m *Model) tea.Cmd {
			return m.remove(tg, true)
		})
	case r.method == proto.MethodDashboardSubscribe || r.method == proto.MethodDashboardUnsubscribe:
		// Settled above; the history widgets say "unavailable".
	case r.method == proto.MethodFSGit:
		if r.action == actDashGit {
			m.worktreeReady(r, nil)
		} else if r.version == m.git.version {
			m.git.status = nil
		}
	case r.action == actFooter:
		if e.Reason == "selection_conflict" && t != nil {
			m.warn(m.tr("Selection changed · review and select again", "选择已变化 · 请核对并重新选择"))
			return m.subscribe(t)
		}
		m.finishFooter(r, t, e)
		if lost {
			return m.lost(t)
		}
	case r.method == proto.MethodFastGet || r.method == proto.MethodFastSet:
		m.fastFailed(r, e)
	case r.method == proto.MethodModelsPreview:
		if m.routes && r.action == "" && r.step == 0 && e.Code != proto.CodeUnknownMethod {
			r.step++ // Retry only the background directory read, never the send.
			return m.call(r, proto.ModelsPreviewParams{Cwd: r.cwd})
		}
	case r.method == proto.MethodDaemonReload:
		return m.reloadFailed(e)
	case r.method == proto.MethodProjectsList && r.action == "":
		return m.projectsUnsupported(e)
	case strings.HasPrefix(r.method, "projects."):
		return m.projectsFailed(r, e)
	case r.method == proto.MethodFSDirs && r.action == actProjectPath:
		// Path completion is best effort.
	case r.method == proto.MethodSessionCommands, r.method == proto.MethodFSFiles:
		if t != nil && r.method == proto.MethodFSFiles && t.comp.version == r.version {
			t.comp.waiting = false
		}
	case r.action == actResume:
		if p := m.findPopup("resume"); p != nil && p.version == r.version {
			p.resumeBusy = false
			if r.cursor != "" && e.Reason == "list_changed" && !p.resumeRestart {
				p.resumeRestart = true
				return m.refreshResume()
			}
			if p.resumeLegacy {
				p.nextPage = r.cursor
			}
			if len(p.options) == 1 && p.options[0].disabled {
				p.options[0].label = m.tr("Could not load sessions", "无法加载会话")
			}
			m.warn(m.tr("Could not load sessions: ", "无法加载会话：") + line(e.Message))
		}
	case r.action == "" && r.method == proto.MethodSessionsList:
		if r.titleTabs == nil && r.version == m.historyVersion && r.cwd == m.opts.Cwd {
			return m.recentFailed(nil, r.cursor, e)
		}
	case r.action == "" && r.method == proto.MethodSessionsDirs:
		// Background reads are best effort.
	default:
		if lost {
			return m.lost(t)
		}
		if e.Code == proto.CodeReadOnly {
			return m.warn(m.tr("Read-only: ", "只读：") + e.Message)
		}
		return m.fail(m.tr(fmt.Sprintf("%s failed (%s): %s", r.method, e.Code, e.Message), fmt.Sprintf("%s 失败（%s）：%s", r.method, e.Code, e.Message)))
	}
	return nil
}

func (m *Model) staleSubmitFailed(t *tab, op string, e *proto.Error) {
	// A second submit can still be awaiting admission when the first
	// one moves this tab. Restore only the rejected input by operation ID.
	if body, held := t.unsent[op]; held {
		if inputRejectedBeforeWrite(e) {
			t.restoreDraft(body.draft, body.images)
			delete(t.unsent, op)
			delete(t.operations, op)
			m.warn(m.unsentWarning(t, e.Reason))
		} else {
			m.holdOperation(t, op)
		}
	}
}

func (m *Model) sendFailed(r request, t *tab, e *proto.Error, lost bool) tea.Cmd {
	// An error in a setup step stops the sequence before the prompt.
	// An error on the input request itself need not be a refusal.
	if (r.method == proto.MethodSessionSubmit || r.method == proto.MethodSessionPrompt) && !inputRejectedBeforeWrite(e) {
		if t != nil {
			if r.method == proto.MethodSessionSubmit {
				m.holdOperation(t, r.op)
			} else if t.echo != nil {
				m.holdInput(t, operationID(), *t.echo)
			}
			t.echo, t.dirty = nil, true
		}
		return m.warn(m.tr("Input outcome unknown · not resent · ", "输入结果未知 · 未自动重发 · ") + m.keyLabel("mogu.session.pending") + " · " + line(e.Reason+" "+e.Message))
	}
	if t != nil {
		draft, images := r.draft, []view.Image(nil)
		if r.input != nil {
			images = r.input.Images
		}
		if r.method == proto.MethodSessionSubmit {
			// An earlier receipt may already have consumed this body.
			held := t.unsent[r.op]
			draft, images = held.draft, held.images
			delete(t.unsent, r.op)
		} else if t.echo != nil {
			draft, images = t.echo.draft, t.echo.images
		} else if r.method == proto.MethodSessionPrompt {
			draft = "" // the echo already appeared in native history
		}
		t.echo, t.dirty, t.sending = nil, true, false
		t.restoreDraft(draft, images)
	}
	notify := m.notify
	if t != nil && (r.method == proto.MethodSessionNew || r.action == actCreate) {
		notify = func(level, text string) tea.Cmd { return m.notifyCreation(t, level, text) }
	}
	en, zh := "Send", "发送"
	if r.method == proto.MethodSessionNew {
		en, zh = "Creating the session", "新建会话"
	} else if r.action == actApplyStaged {
		en, zh = "Applying model settings", "应用模型设置"
	}
	if r.method == proto.MethodSessionNew && t != nil && r.op != "" && r.op == t.creationID && e.Code == proto.CodeUnavailable && e.Reason == "creation_unconfirmed" {
		// Look up the original creation once. Never repeat session.new or submit.
		notify(levelWarning, m.tr("Draft restored · checking creation receipt…", "草稿已恢复 · 正在查询创建回执…"))
		return m.queryOperation(t, r.op, true)
	}
	if e.Reason == "unsupported_images" || e.Reason == "unsupported_thinking" {
		return notify(levelWarning, m.unsentWarning(t, e.Reason))
	}
	if e.Reason == "reconciliation_required" {
		return notify(levelWarning, m.tr("Native history tail needs verification · input kept, not resent", "原生历史尾部尚待核验 · 输入已保留，未重发"))
	}
	if e.Reason == "selection_conflict" {
		notify(levelWarning, m.tr("Selection changed on another client · review the next model; draft retained", "其他客户端已更改选择 · 请核对下轮模型，草稿已保留"))
		if t != nil {
			return m.subscribe(t)
		}
	}
	if e.Code == proto.CodeUnknown {
		notify(levelError, m.tr(en+" result unknown; not retried. Draft restored, check before sending again · ", zh+"结果未知，未自动重发；草稿已恢复，请确认后再发送 · ")+line(e.Message))
	} else {
		notify(levelError, m.tr(en+" failed ("+line(e.Code)+"): "+line(e.Message)+" · draft restored", zh+"失败（"+line(e.Code)+"）："+line(e.Message)+" · 草稿已恢复"))
	}
	if lost {
		return m.lost(t)
	}
	return nil
}

func (m *Model) permanentDeleteFailed(r request, e *proto.Error) tea.Cmd {
	if r.action == actArchivedEdit && (e.Reason == "hide_only" || e.Reason == "delete_referenced" || e.Reason == "logical_session_required") {
		m.warn(m.tr("This session cannot be permanently deleted", "该会话无法永久删除"))
		return m.refreshResume()
	}
	switch e.Reason {
	case "delete_referenced":
		return m.confirmArchive(r.logicalID, r.tab, m.tr("A fork or attached thread still references this Codex session. Archive it and keep its native history?", "仍有分支或附属线程引用此 Codex 会话，无法删除。仅归档会话并保留原生历史？"))
	case "hide_only":
		return m.confirmArchive(r.logicalID, r.tab, m.tr("This Codex version cannot delete threads. Archive the session and keep its native history?", "此版本的 Codex 不支持删除线程。仅归档会话并保留原生历史？"))
	case "delete_changed":
		m.warn(m.tr("Session changed. Review it before deleting again.", "会话已变化，请重新查看后再确认删除。"))
	case "delete_partial":
		m.fail(m.tr("Only part of the history was deleted. Review the remaining sessions.", "仅删除了部分历史，请检查剩余会话。"))
	case "delete_unknown":
		m.fail(m.tr("Deletion outcome unknown. Check native history before retrying.", "删除结果未知，请先检查原生历史，勿直接重试。"))
	default:
		m.fail(m.tr("Delete failed: ", "删除失败：") + line(e.Message))
	}
	return tea.Batch(m.refreshLater(), m.refreshResume())
}
