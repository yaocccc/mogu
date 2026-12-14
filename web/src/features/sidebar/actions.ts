import { reactive } from 'vue'
import { Codes, Methods, type Project, type ProjectRef } from '@/protocol/types'
import { errorCode, errorMessage, isMoguError, LocalCodes, type MoguError } from '@/protocol/errors'
import { inWorkspace } from '@/stores/daemons'
import { call, connection, isOpen } from '@/stores/connection'
import { applyProjects, daemon, logicalSessions } from '@/stores/daemon'
import { closeSession, forgetSession, tabByLogicalId, type Tab } from '@/stores/sessions'
import { forgetSessionImages } from '@/stores/attachments'
import { projectRef, selectProject, workspace } from '@/stores/workspace'
import { openLayer, revealSidebar, toast } from '@/stores/ui'
import { t } from '@/lib/i18n'
import ConfirmDialog from './ConfirmDialog.vue'
import NameForm from './NameForm.vue'
import ResumeDialog from './ResumeDialog.vue'
import type { MenuEntry } from '@/ui'
import { sameProject, summaryTitle, type HistoryRow } from './history'

/**
 * Sidebar state shared by its components and commands, and the actions on
 * projects and sessions. Nothing here leaves the sidebar folder.
 */
export const sidebar = reactive({
  /** The project picker is open. */
  pickerOpen: false,
})

export { revealSidebar }

export function openProjectPicker(): void {
  inWorkspace(showProjectPicker)
}

function showProjectPicker() {
  if (!daemon.projectsSupported) {
    toast('info', t('This daemon has no project list (projects.*) · using its directory', '该 daemon 不支持项目列表（projects.*）· 使用其目录'))
  }
  revealSidebar()
  sidebar.pickerOpen = true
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
export async function addProject(name: string, cwd: string): Promise<void> {
  const v = await call(Methods.ProjectsAdd, { name, cwd })
  applyProjects(v)
  // The daemon resolves "~" and cleans the path: take its entry.
  const list = v.projects ?? []
  const added = list.find((p) => p.name === name && (p.cwd === cwd || cwd.startsWith('~'))) ?? list.find((p) => p.name === name)
  if (added) await chooseProject(added)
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

// ---- sessions ----

export interface SessionTarget {
  archived?: boolean
  nativeDelete?: boolean
  deleteAll?: string
  logicalId?: string
  file: string
  session?: string
  title: string
}

export function tabTarget(tab: Tab | null | undefined, title: string): SessionTarget | null {
  if (!tab) return null
  const info = daemon.live.find(s => (tab.session && s.session === tab.session) || (tab.logicalId && s.logicalId === tab.logicalId)) ?? tab.snapshot?.meta
  return { logicalId: tab.logicalId, archived: info?.hidden, nativeDelete: info?.nativeDelete, deleteAll: info?.deleteAll, file: tab.snapshot?.meta.file || tab.file || info?.file || '', session: tab.session, title }
}

export function rowTarget(row: HistoryRow, archived = false): SessionTarget {
  const { logicalId, nativeDelete, deleteAll, file } = row.summary
  return { logicalId, nativeDelete, deleteAll, file, archived, session: row.session, title: summaryTitle(row.summary) }
}

export function canDelete(target: SessionTarget, logical: boolean): boolean {
  return !!(target.file || (logical && target.logicalId && (target.nativeDelete || target.deleteAll)))
}

export function sessionMenu(target: SessionTarget, logical: boolean, restore?: () => void): MenuEntry[] {
  const { logicalId, file } = target
  if (!file && !logicalId) return []
  const menu: MenuEntry[] = [
    { id: 'rename', label: t('Rename…', '重命名…'), icon: 'edit', run: () => inWorkspace(() => askRename(target)) },
  ]
  if (logical && logicalId) {
    if (restore) menu.push({ id: 'restore', label: t('Restore', '恢复'), icon: 'back', run: restore })
    else menu.push({ id: 'archive', label: t('Archive…', '归档…'), icon: 'archive', run: () => inWorkspace(() => askArchive(logicalId)) })
  }
  menu.push({
    id: 'delete', label: t('Delete…', '删除…'), icon: 'trash',
    disabled: !canDelete(target, logical) ? t('Permanent deletion is not supported for this session.', '此会话不支持永久删除。') : undefined,
    run: () => inWorkspace(() => askDelete(target)),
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
  if (!logicalId || !logicalSessions()) return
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

export function askDelete(target: SessionTarget | null): void {
  if (!target) return
  const generation = connection.generation
  const logical = logicalSessions() && target.logicalId
  if (logical && target.deleteAll) {
    openLayer(ConfirmDialog, {
      title: t('Delete all session history?', '删除全部会话历史？'),
      message: t(`Permanently delete all native histories for “${target.title}”, including all Codex-spawned subthreads? This cannot be undone.`, `永久删除“${target.title}”的全部原生会话及 Codex 派生的所有子线程？此操作不可撤销。`),
      confirm: t('Delete all', '全部删除'),
      run: () => deleteSession({ ...target, file: '' }, false, generation),
    })
    return
  }
  if (!target.file && logical && !target.nativeDelete) {
    if (target.archived) toast('warning', t('Permanent deletion is not supported for this session.', '此会话不支持永久删除。'))
    else askArchive(logical)
    return
  }
  if (!target.file && !logical) {
    toast('warning', t('This session is not saved yet, so there is no history to delete; close the tab instead', '该会话尚未保存到磁盘，无可删除的历史；可直接关闭标签'))
    return
  }
  openLayer(ConfirmDialog, {
    title: t('Delete session?', '删除会话？'),
    message: t(`“${target.title}” and its file are deleted permanently.`, `将永久删除“${target.title}”及其会话文件。`),
    confirm: t('Delete', '删除'),
    run: () => deleteSession(target, false, generation),
  })
}

export async function deleteSession(target: SessionTarget, force: boolean, generation = connection.generation): Promise<void> {
  if (generation !== connection.generation || (force && (!target.file || target.archived))) return
  // Archived Pi rows still have a file, but are not addressable through the legacy file path.
  if (target.archived && (!target.logicalId || !logicalSessions())) return
  try {
    if (!target.file && !(target.logicalId && (target.nativeDelete || target.deleteAll) && logicalSessions())) return
    const address = target.file && !target.archived ? { file: target.file } : { logicalId: target.logicalId, deleteAll: target.deleteAll }
    await call(Methods.SessionsDelete, force ? { ...address, force: true } : address)
  } catch (e) {
    if (generation !== connection.generation) return
    if (target.archived && isMoguError(e) && ['hide_only', 'delete_referenced', 'logical_session_required'].includes(e.reason ?? '')) {
      daemon.historyVersion++
      toast('warning', t('This session cannot be permanently deleted. It is still archived.', '此会话无法永久删除，仍保留在已归档中。'))
      return
    }
    if (target.deleteAll && target.logicalId && isMoguError(e) && e.code === Codes.Unavailable) {
      daemon.historyVersion++
      switch (e.reason) {
        case 'hide_only':
          askArchive(target.logicalId, t('This Codex version cannot delete threads. Archive the session and keep its native history?', '此版本的 Codex 不支持删除线程。归档会话并保留原生历史？'))
          return
        case 'delete_referenced':
          askArchive(target.logicalId, t('A fork or attached thread still references this Codex session. Archive it and keep its native history?', '仍有分支或附属线程引用此 Codex 会话，无法删除。归档会话并保留原生历史？'))
          return
        case 'delete_changed':
          toast('warning', t('Session changed. Review it before deleting again.', '会话已变化，请重新查看后再确认删除。'))
          return
        case 'delete_partial':
          toast('error', t('Only part of the history was deleted. Review the remaining sessions.', '仅删除了部分历史，请检查剩余会话。'))
          return
        case 'delete_unknown':
          toast('error', t('Deletion outcome unknown. Check native history before retrying.', '删除结果未知，请先检查原生历史，勿直接重试。'))
          return
      }
    }
    if (isMoguError(e) && e.code === Codes.Unavailable && e.reason === 'hide_only') {
      toast('warning', t('This session can only be archived.', '该会话只能归档。'))
      daemon.historyVersion++
      return
    }
    if (isMoguError(e) && e.reason === 'logical_session_required' && logicalSessions()) {
      if (target.logicalId) {
        askArchive(target.logicalId, t('This session cannot be permanently deleted. Archive it and keep its native history?', '无法永久删除此会话，归档会话并保留原生历史？'))
      } else {
        daemon.historyVersion++
        toast('warning', t('Refreshing the list; select the session again', '正在刷新列表，请重新选择会话'))
      }
      return
    }
    if (target.file && !target.archived && errorCode(e) === Codes.Busy && !force) {
      openLayer(ConfirmDialog, {
        title: t('Session is running', '会话正在运行'),
        message: t('Deleting stops the running task first. Force delete?', '删除会先中止正在运行的任务。确定强制删除？'),
        confirm: t('Force delete', '强制删除'),
        run: () => deleteSession(target, true, generation),
      })
      return
    }
    toast('error', t('Delete failed: ', '删除失败：') + errorMessage(e))
    return
  }
  if (generation !== connection.generation) return
  forgetDeleted(target)
  toast('success', t('Session deleted', '已删除会话'))
}

function forgetDeleted(target: SessionTarget) {
  forgetSessionImages(target)
  forgetSession(target)
}

// Use public error categories only: native messages may include paths or session IDs.
function archiveRefusal({ code, reason }: MoguError): string {
  if (code === Codes.BadRequest || code === Codes.UnknownMethod || reason === 'feature_required') {
    return t('The daemon may not support safe clearing. Check its version.', 'daemon 可能不支持安全清空，请检查版本。')
  }
  if (code === Codes.Busy || code === Codes.ReadOnly || reason === 'writer_busy') {
    return t('A session is busy or read-only. Check active sessions.', '会话忙碌或只读，请检查运行中的会话。')
  }
  switch (reason) {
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

/** Never fall back to deleting an active session, including on an older daemon. */
export async function clearArchive(targets: SessionTarget[], generation: number) {
  let deleted = 0, skipped = 0, refused = 0, partial = 0, unknown = 0
  let hint = ''
  for (const target of targets) {
    if (generation !== connection.generation || !isOpen() || !logicalSessions()) break
    if (!target.archived || !target.logicalId || !canDelete(target, true)) {
      skipped++
      continue
    }
    try {
      await call(Methods.SessionsDelete, { archivedId: target.logicalId, deleteAll: target.deleteAll })
    } catch (e) {
      if (isMoguError(e) && e.local && e.code === LocalCodes.NotConnected) break // not sent
      if (!isMoguError(e) || e.local || e.code === Codes.Unknown || e.reason === 'delete_unknown') {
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
    forgetDeleted(target)
    deleted++
  }
  if (generation !== connection.generation) return
  if (deleted === targets.length) {
    toast('success', t(`Deleted ${deleted} archived sessions.`, `已删除 ${deleted} 个归档会话。`))
    return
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
}

export function openResume(): void {
  inWorkspace(() => openLayer(ResumeDialog, { cwd: workspace.cwd }))
}
