import { onScopeDispose, reactive, shallowReactive } from 'vue'
import { Codes, Methods, type Project, type ProjectRef, type SessionsDeleteParams, type SessionsDeletePreviewResult, type SessionSummary } from '@/protocol/types'
import { errorCode, errorMessage, isMoguError, LocalCodes, type MoguError } from '@/protocol/errors'
import { inWorkspace } from '@/stores/daemons'
import { call, connection, isOpen } from '@/stores/connection'
import { applyProjects, daemon, liveSession } from '@/stores/daemon'
import { closeSession, forgetSession, tabByLogicalId, tabLive, type Tab } from '@/stores/sessions'
import { projectRef, sameProject, selectProject, workspace } from '@/stores/workspace'
import { displayPath, oneLine, plainLines } from '@/lib/format'
import { openLayer, revealSidebar, toast } from '@/stores/ui'
import { t } from '@/lib/i18n'
import NameForm from './NameForm.vue'
import ResumeDialog from './ResumeDialog.vue'
import WorktreeDelete from './WorktreeDelete.vue'
import { ConfirmDialog, type MenuEntry } from '@/ui'
import { summaryTitle, type HistoryRow } from './history'

/**
 * Sidebar state shared by its components and commands, and the actions on
 * projects and sessions. Nothing here leaves the sidebar folder.
 */
export const sidebar = reactive({
  /** The project picker is open. */
  pickerOpen: false,
})

export function openProjectPicker(): void {
  inWorkspace(() => {
    revealSidebar()
    sidebar.pickerOpen = true
  })
}

// ---- projects ----

/**
 * chooseProject selects a project for this page and marks it most recently
 * used (shared). The selection never changes other pages.
 */
export async function chooseProject(p: ProjectRef): Promise<void> {
  sidebar.pickerOpen = false
  selectProject(p)
  try {
    applyProjects(await call(Methods.ProjectsUse, projectRef(p)))
  } catch (e) {
    toast('warning', t('Could not mark the project as used: ', '无法标记项目为最近使用：') + errorMessage(e))
  }
}

export function openProjectForm(opts: { setup?: boolean; rename?: Project } = {}): void {
  sidebar.pickerOpen = false
  openLayer(NameForm, { setup: !!opts.setup, rename: opts.rename ? projectRef(opts.rename) : null })
}

/** addProject creates a project and selects it; it throws for the form to show. */
export async function addProject(name: string, cwd: string): Promise<boolean> {
  const v = await call(Methods.ProjectsAdd, { name, cwd })
  applyProjects(v)
  // The daemon resolves "~" and cleans the path: take its entry.
  const list = v.projects ?? []
  const added = list.find((p) => p.name === name && (p.cwd === cwd || cwd.startsWith('~'))) ?? list.find((p) => p.name === name)
  if (!added) return false
  await chooseProject(added)
  return true
}

export async function renameProject(ref: ProjectRef, newName: string): Promise<void> {
  applyProjects(await call(Methods.ProjectsRename, { ...projectRef(ref), newName }))
  if (sameProject(workspace.project, ref)) selectProject({ name: newName, cwd: ref.cwd })
}

async function changeProject(p: Project, action: 'pin' | 'remove'): Promise<void> {
  try {
    const list = action === 'pin'
      ? await call(Methods.ProjectsPin, { ...projectRef(p), pinned: !p.pinned })
      : await call(Methods.ProjectsDelete, projectRef(p))
    applyProjects(list)
    if (action === 'remove') toast('success', t('Project removed', '已移除项目'))
  } catch (e) {
    toast('error', t('Project action failed: ', '项目操作失败：') + errorMessage(e))
  }
}

export const pinProject = (p: Project) => changeProject(p, 'pin')

export function askDeleteProject(p: Project): void {
  sidebar.pickerOpen = false
  openLayer(ConfirmDialog, {
    title: t('Delete project?', '删除项目？'),
    message: t(`Only removes “${p.name}” from the list; no directory or session is deleted.`, `仅从列表中移除“${p.name}”，不会删除目录或会话。`),
    confirm: t('Delete', '删除'),
    run: () => changeProject(p, 'remove'),
  })
}

export function projectMenu(p: Project, onPin?: () => void): MenuEntry[] {
  return [
    { id: 'pin', label: p.pinned ? t('Unpin', '取消置顶') : t('Pin to top', '置顶'), icon: 'pin', run: () => inWorkspace(() => {
      onPin?.()
      void pinProject(p)
    }) },
    { id: 'rename', label: t('Rename…', '重命名…'), icon: 'edit', run: () => inWorkspace(() => openProjectForm({ rename: p })) },
    { id: 'delete', label: t('Remove from list…', '从列表移除…'), icon: 'trash', run: () => inWorkspace(() => askDeleteProject(p)) },
  ]
}

// ---- sessions ----

export interface SessionTarget {
  worktree?: string
  archived?: boolean
  nativeDelete?: boolean
  deleteAll?: string
  logicalId?: string
  file: string
  session?: string
  title: string
}

function worktreeOf(info?: { projectCwd?: string; cwd: string; delegatedBy?: string }) {
  if (info?.delegatedBy) return undefined
  return info?.projectCwd && info.cwd && info.projectCwd !== info.cwd ? info.cwd : undefined
}

export function tabTarget(tab: Tab | null | undefined, title: string, summary?: SessionSummary): SessionTarget | null {
  if (!tab) return null
  const meta = tab.snapshot?.meta
  const info = (tab.session ? liveSession(tab.session) : undefined) ?? tabLive(tab) ?? meta ?? tab.summary
  return {
    logicalId: tab.logicalId, archived: info?.hidden, nativeDelete: info?.nativeDelete,
    deleteAll: info?.deleteAll ?? summary?.deleteAll,
    worktree: tab.delegatedBy || info?.delegatedBy || meta?.delegatedBy || tab.summary?.delegatedBy ? undefined : worktreeOf(summary ?? info),
    file: meta?.file || tab.file || info?.file || '', session: tab.session, title,
  }
}

export function rowTarget(row: HistoryRow, archived = false): SessionTarget {
  const { logicalId, nativeDelete, deleteAll, file } = row.summary
  return { worktree: worktreeOf(row.summary), logicalId, nativeDelete, deleteAll, file, archived, session: row.session, title: summaryTitle(row.summary) }
}

export function canDelete(target: SessionTarget): boolean {
  return !!(target.file || (target.logicalId && (target.nativeDelete || target.deleteAll)))
}

export function sessionMenu(target: SessionTarget, restore?: () => void): MenuEntry[] {
  const { logicalId, file } = target
  if (!file && !logicalId) return []
  const generation = connection.generation
  const menu: MenuEntry[] = [
    { id: 'rename', label: t('Rename…', '重命名…'), icon: 'edit', run: () => inWorkspace(() => askRename(target)) },
  ]
  if (logicalId) {
    if (restore) menu.push({ id: 'restore', label: t('Restore', '恢复'), icon: 'back', run: restore })
    else menu.push({ id: 'archive', label: t('Archive…', '归档…'), icon: 'archive', run: () => inWorkspace(() => askArchive(logicalId)) })
  }
  menu.push({
    id: 'delete', label: t('Delete…', '删除…'), icon: 'trash',
    disabled: !canDelete(target) ? t('Permanent deletion is not supported for this session.', '此会话不支持永久删除。') : undefined,
    run: () => {
      if (generation === connection.generation) inWorkspace(() => askDelete(target))
    },
  })
  return menu
}

export function askRename(target: SessionTarget | null): void {
  if (!target) return
  if (!target.file && !target.logicalId) {
    toast('warning', t('This session is not saved yet (the file appears after the first message); it cannot be renamed', '该会话尚未保存到磁盘（发送第一条消息后才有会话文件），暂不能重命名'))
    return
  }
  openLayer(NameForm, { target })
}

export async function renameSession(target: SessionTarget, name: string): Promise<void> {
  await call(Methods.SessionsRename, target.logicalId ? {logicalId: target.logicalId, name} : { file: target.file, name })
  toast('success', t('Renamed', '已重命名'))
}

export function askArchive(logicalId: string, message = t(
  'The native history is kept. Restore the session from Archived in the session picker.',
  '保留原生历史，可在会话搜索的「已归档」中恢复。',
)): void {
  if (!logicalId) return
  const generation = connection.generation
  openLayer(ConfirmDialog, {
    title: t('Archive this session?', '归档此会话？'), message, confirm: t('Archive', '归档'),
    run: async () => {
      if (generation !== connection.generation) return
      try {
        await call(Methods.SessionsHide, { logicalId })
        if (generation !== connection.generation) return
        const tab = tabByLogicalId(logicalId)
        if (tab) closeSession(tab.id)
      } catch (e) {
        if (generation === connection.generation) toast('error', t('Cannot archive this session: ', '无法归档会话：') + errorMessage(e))
      }
    },
  })
}

// Preview and confirmation must address the same session, regardless of the worktree checkbox.
function deleteAddress({ archived, logicalId, deleteAll, file, worktree }: SessionTarget): SessionsDeleteParams {
  if (archived) return { archivedId: logicalId, deleteAll }
  return logicalId && (worktree || deleteAll || !file) ? { logicalId, deleteAll } : { file }
}

export async function askDelete(source: SessionTarget | null) {
  if (!source || !isOpen() || deletionPending(source)) return
  const target = { ...source }
  const generation = connection.generation
  const { logicalId, file, title, worktree } = target
  const all = !!(logicalId && target.deleteAll)
  if (!file && logicalId && !target.nativeDelete && !all) {
    if (target.archived) toast('warning', t('Permanent deletion is not supported for this session.', '此会话不支持永久删除。'))
    else askArchive(logicalId)
    return
  }
  if (!file && !logicalId) {
    toast('warning', t('This session is not saved yet, so there is no history to delete; close the tab instead', '该会话尚未保存到磁盘，无可删除的历史；可直接关闭标签'))
    return
  }
  if (target.archived && !logicalId) return
  let preview: SessionsDeletePreviewResult
  try {
    preview = await call(Methods.SessionsDeletePreview, deleteAddress(target))
  } catch (e) {
    if (generation === connection.generation) deleteFailed(target, e)
    return
  }
  if (generation !== connection.generation || !isOpen()) return
  const { deleteSubagents, subagentCount = 0, subagentWorktreeCount = 0,
    deleteBranches, worktreeBranch = false, subagentBranchCount = 0 } = preview ?? {}
  if (!preview || typeof preview !== 'object' || Array.isArray(preview) ||
      (deleteSubagents !== undefined && typeof deleteSubagents !== 'string') ||
      !Number.isSafeInteger(subagentCount) || subagentCount < 0 || !!subagentCount !== !!deleteSubagents ||
      !Number.isSafeInteger(subagentWorktreeCount) || subagentWorktreeCount < 0 || subagentWorktreeCount > subagentCount ||
      (deleteBranches !== undefined && typeof deleteBranches !== 'string') ||
      typeof worktreeBranch !== 'boolean' ||
      !Number.isSafeInteger(subagentBranchCount) || subagentBranchCount < 0 || subagentBranchCount > subagentWorktreeCount ||
      (worktreeBranch || subagentBranchCount > 0) !== !!deleteBranches) {
    toast('error', t('Could not verify the deletion scope.', '无法核实删除范围。'))
    return
  }
  const path = worktree ? plainLines(displayPath(worktree, daemon.info?.home)) : undefined
  const parentWorktree = path ? worktree : undefined
  const canRemoveParentBranch = Boolean(parentWorktree && worktreeBranch)
  const run = (remove = false) => {
    const removeWorktree = remove ? parentWorktree : undefined
    const expectedBranches = (removeWorktree && canRemoveParentBranch ? 1 : 0) + subagentBranchCount
    return deleteSession(target, generation, removeWorktree, deleteSubagents,
      deleteBranches && expectedBranches > 0 ? { token: deleteBranches, count: expectedBranches } : undefined)
  }
  if (parentWorktree || subagentCount) {
    openLayer(WorktreeDelete, {
      name: oneLine(title), path,
      all, subagentCount, subagentWorktreeCount,
      worktreeBranch: canRemoveParentBranch, subagentBranchCount,
      run,
    })
    return
  }
  openLayer(ConfirmDialog, {
    title: all ? t('Delete all session history?', '删除全部会话历史？') : t('Delete session?', '删除会话？'),
    message: all
      ? t(`Permanently delete all native histories for “${title}”, including all spawned subthreads?`, `永久删除“${title}”的全部原生会话及派生的所有子线程？`)
      : t(`“${title}” and its file are deleted permanently.`, `将永久删除“${title}”及其会话文件。`),
    confirm: all ? t('Delete all', '全部删除') : t('Delete', '删除'),
    run,
  })
}

const pendingDeletes = shallowReactive(new Map<SessionTarget, number>())

type SessionRef = Pick<SessionTarget, 'logicalId' | 'file' | 'session'>
function matchesDeletion(target: SessionRef, row: SessionRef) {
  if (target.logicalId && row.logicalId) return target.logicalId === row.logicalId
  return !!((target.file && target.file === row.file) || (target.session && target.session === row.session))
}

const deleteListeners = new Set<(matches: (row: SessionRef) => boolean) => void>()

export function onSessionDeleted(listener: (matches: (row: SessionRef) => boolean) => void) {
  deleteListeners.add(listener)
  onScopeDispose(() => deleteListeners.delete(listener))
}

export function deletionPending(row: SessionRef): boolean {
  for (const [target, generation] of pendingDeletes) {
    if (generation === connection.generation && matchesDeletion(target, row)) return true
  }
  return false
}

function deletionUnknown() {
  return t(
    'Deletion outcome unknown. Check native history before retrying. If writes to this session remain blocked, you may need to restart mogud after active tasks finish.',
    '删除结果未知，先检查原生历史，勿直接重试。若本会话仍无法写入，可能需在任务结束后重启 mogud。',
  )
}

export async function deleteSession(
  target: SessionTarget,
  generation = connection.generation,
  removeWorktree?: string,
  deleteSubagents?: string,
  branches?: { token: string; count: number },
) {
  if (removeWorktree && removeWorktree !== target.worktree) return
  if (branches && !removeWorktree && !deleteSubagents) return
  const params: SessionsDeleteParams = { ...deleteAddress(target), removeWorktree, deleteSubagents }
  if (branches) params.deleteBranches = branches.token
  if (generation !== connection.generation || !isOpen() || deletionPending(target)) return
  if (!canDelete(target) || (target.archived && !target.logicalId)) return
  pendingDeletes.set(target, generation)
  let removed = false
  let childrenIncomplete = false
  let branchesRemoved = 0
  try {
    const result = await call(Methods.SessionsDelete, params, removeWorktree || deleteSubagents ? { timeout: 105_000 } : undefined)
    removed = result?.worktreeRemoved === true
    childrenIncomplete = result?.subagentWorktreesIncomplete === true
    const count = result?.branchesRemoved
    branchesRemoved = typeof count === 'number' && Number.isSafeInteger(count) && count >= 0 ? count : 0
  } catch (e) {
    if (generation === connection.generation) deleteFailed(target, e, !!deleteSubagents)
    return
  } finally {
    pendingDeletes.delete(target)
  }
  if (generation !== connection.generation) return
  forgetSession(target, !!deleteSubagents)
  if (!target.archived) {
    for (const listener of deleteListeners) listener(row => matchesDeletion(target, row))
  }
  const kept = (branches?.count ?? 0) - branchesRemoved
  let warning = ''
  if (childrenIncomplete) {
    warning = removeWorktree && !removed
      ? t('Session deleted, worktree not removed; not all subagent worktrees were removed.',
        '会话已删除，但当前会话工作树未删除，子会话工作树未全部删除。')
      : t('Session deleted, but not all subagent worktrees were removed.', '会话已删除，但子会话工作树未全部删除。')
  } else if (removeWorktree && !removed) {
    warning = t('Session deleted, worktree not removed', '会话已删除，但工作树未删除')
    if (kept > 0) warning += t('.', '。')
  }
  if (kept > 0) {
    warning = (warning || t('Session deleted.', '会话已删除。')) + t(
      ` ${kept} local Git branch${kept === 1 ? ' was' : 'es were'} kept.`, `${kept} 个本地 Git 分支保留。`)
  }
  if (warning) toast('warning', warning)
  else toast('success', t('Session deleted', '已删除会话'))
}

function deleteFailed(target: SessionTarget, e: unknown, cascade = false) {
  if (isMoguError(e) && e.code === Codes.Conflict && e.reason === 'subagents_changed') {
    daemon.historyVersion++
    toast('warning', t('The subagents changed. Review the sessions before deleting again.', '子会话已变化，请重新查看后再确认删除。'))
    return
  }
  if (cascade && isMoguError(e) && ['hide_only', 'delete_referenced', 'logical_session_required'].includes(e.reason)) {
    daemon.historyVersion++
    toast('warning', t('One of these sessions cannot be permanently deleted.', '其中有会话无法永久删除。'))
    return
  }
  if (!target.archived && isMoguError(e) && e.reason === 'logical_session_required') {
    if (target.logicalId) {
      askArchive(target.logicalId, t('This session cannot be permanently deleted. Archive it and keep its native history?', '无法永久删除此会话，归档会话并保留原生历史？'))
    } else {
      daemon.historyVersion++
      toast('warning', t('Refreshing the list; select the session again', '正在刷新列表，请重新选择会话'))
    }
    return
  }
  if (target.archived && isMoguError(e) && ['hide_only', 'delete_referenced', 'logical_session_required'].includes(e.reason ?? '')) {
    daemon.historyVersion++
    toast('warning', t('This session cannot be permanently deleted. It is still archived.', '此会话无法永久删除，仍保留在已归档中。'))
    return
  }
  if (isMoguError(e) && e.code === Codes.Unavailable && ['delete_changed', 'delete_partial', 'delete_unknown'].includes(e.reason)) {
    daemon.historyVersion++
    if (e.reason === 'delete_unknown') toast('error', deletionUnknown())
    else if (e.reason === 'delete_partial') toast('error', t('Only part of the history was deleted. Review the remaining sessions.', '仅删除了部分历史，请检查剩余会话。'))
    else toast('warning', t('Session changed. Review it before deleting again.', '会话已变化，请重新查看后再确认删除。'))
    return
  }
  if (target.deleteAll && target.logicalId && isMoguError(e) && e.code === Codes.Unavailable) {
    daemon.historyVersion++
    switch (e.reason) {
      case 'hide_only':
        askArchive(target.logicalId, t('This backend cannot delete threads. Archive the session and keep its native history?', '此后端不支持删除线程。归档会话并保留原生历史？'))
        return
      case 'delete_referenced':
        askArchive(target.logicalId, t('A fork or attached thread still references this session. Archive it and keep its native history?', '仍有分支或附属线程引用此会话，无法删除。归档会话并保留原生历史？'))
        return
    }
  }
  if (isMoguError(e) && e.code === Codes.Unavailable && e.reason === 'hide_only') {
    toast('warning', t('This session can only be archived.', '该会话只能归档。'))
    daemon.historyVersion++
    return
  }

  if (errorCode(e) === Codes.Busy) {
    toast('warning', errorMessage(e) + t(' · Wait for the task to finish or stop it separately, then retry deletion.', ' · 请等待任务完成或单独停止会话，再重试删除。'))
    return
  }
  toast('error', t('Delete failed: ', '删除失败：') + errorMessage(e))
}

// Use public error categories only: native messages may include paths or session IDs.
function archiveRefusal({ code, reason }: MoguError): string {
  if (code === Codes.BadRequest) {
    return t('The daemon may not support safe clearing. Check its version.', 'daemon 可能不支持安全清空，请检查版本。')
  }
  if (code === Codes.Busy || code === Codes.ReadOnly || reason === 'writer_busy') {
    return t('A session is busy or read-only. Check active sessions.', '会话忙碌或只读，请检查运行中的会话。')
  }
  switch (reason) {
    case 'subagents_changed':
      return t('Delete sessions with subagents individually to confirm the group.', '请单独选择有子会话的会话，确认后一起删除。')
    case 'delete_changed':
      return t('A session was restored or changed. Refresh the archive.', '会话已恢复或发生变化，请刷新归档。')
    case 'unverified_identity':
      return t('Session identity could not be verified. Check the original files.', '无法核验会话身份，请检查原始文件。')
    case 'hide_only':
    case 'delete_referenced':
    case 'logical_session_required':
      return t('The backend does not allow permanent deletion of this history.', '后端不允许永久删除此历史。')
    case 'native_owner_unavailable':
    case 'native_mutation_unavailable':
      return t('Native deletion is unavailable. Check the owning backend.', '原生删除不可用，请检查会话所属后端。')
    default:
      return t('Check the remaining history before retrying.', '请核查剩余历史后再试。')
  }
}

/** Never fall back to deleting an active session. */
export async function clearArchive(targets: SessionTarget[], generation: number) {
  let deleted = 0, skipped = 0, refused = 0, partial = 0, unknown = 0
  let hint = ''
  for (const target of targets) {
    if (generation !== connection.generation || !isOpen()) break
    if (!target.archived || !target.logicalId || !canDelete(target)) {
      skipped++
      continue
    }
    try {
      await call(Methods.SessionsDelete, { archivedId: target.logicalId, deleteAll: target.deleteAll })
    } catch (e) {
      if (isMoguError(e) && e.local && e.code === LocalCodes.NotConnected) break // not sent
      if (isMoguError(e) && !e.local && e.reason === 'delete_unknown') {
        unknown++
        hint = deletionUnknown()
        break
      }
      if (!isMoguError(e) || e.local || e.code === Codes.Unknown) {
        unknown++
        hint = isMoguError(e) && e.local && e.code === Codes.Unknown
          ? t('Timed out or disconnected. Check native history before retrying.', '请求超时或连接中断，请核查原生历史后再试。')
          : t('No definitive reply. Check native history before retrying.', '未收到明确结果，请先核查原生历史再重试。')
        break
      }
      if (e.code === Codes.BadRequest) {
        refused++
        hint = archiveRefusal(e)
        break
      }
      if (e.reason === 'delete_partial') {
        partial++
        hint = t('Some native history was deleted. Check what remains before retrying.', '部分原生历史已删除，请先核查剩余历史再重试。')
      } else {
        refused++
        hint ||= archiveRefusal(e)
      }
      continue
    }
    if (generation !== connection.generation) break
    forgetSession(target)
    deleted++
  }
  if (generation !== connection.generation) return false
  if (deleted === targets.length) {
    toast('success', t(`Deleted ${deleted} archived sessions.`, `已删除 ${deleted} 个归档会话。`))
    return true
  }
  const pending = targets.length - deleted - skipped - refused - partial - unknown
  const counts = [t(`Confirmed deletion of ${deleted} of ${targets.length} archived sessions`, `共 ${targets.length} 个归档会话，已确认删除 ${deleted} 个`)]
  if (skipped) counts.push(t(`${skipped} skipped (unsupported)`, `不支持删除，跳过 ${skipped} 个`))
  if (partial) counts.push(t(`${partial} partially deleted`, `部分删除 ${partial} 个`))
  if (refused) counts.push(t(`${refused} refused`, `被拒绝 ${refused} 个`))
  if (unknown) counts.push(t(`${unknown} outcome unknown`, `结果未知 ${unknown} 个`))
  if (pending) {
    counts.push(t(`${pending} not attempted`, `未尝试 ${pending} 个`))
    hint ||= t('Check the daemon connection and archive support.', '请检查 daemon 连接及归档支持。')
  }
  toast('warning', counts.join(t('; ', '；')) + t('. ', '。') + hint)
  return false
}

export function openResume(): void {
  inWorkspace(() => openLayer(ResumeDialog, { cwd: workspace.cwd }))
}
