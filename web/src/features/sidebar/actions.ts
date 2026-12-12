import { reactive } from 'vue'
import { Codes, Methods } from '@/protocol/types'
import type { Project, ProjectRef } from '@/protocol/types'
import { errorCode, errorMessage, isMoguError } from '@/protocol/errors'
import { call, connection } from '@/stores/connection'
import { applyProjects, daemon } from '@/stores/daemon'
import { closeSession, forgetSession, sessions } from '@/stores/sessions'
import { forgetSessionImages } from '@/features/composer/state'
import type { Tab } from '@/stores/sessions'
import { selectProject, workspace } from '@/stores/workspace'
import { openLayer, setSidebarHidden, toast, ui } from '@/stores/ui'
import { narrow } from '@/lib/media'
import { t } from '@/lib/i18n'
import ConfirmDialog from './ConfirmDialog.vue'
import ProjectForm from './ProjectForm.vue'
import RenameDialog from './RenameDialog.vue'
import ResumeDialog from './ResumeDialog.vue'
import { sameProject } from './history'

/**
 * Sidebar state shared by its components and commands, and the actions on
 * projects and sessions. Nothing here leaves the sidebar folder.
 */
export const sidebar = reactive({
  /** The project picker is open. */
  pickerOpen: false,
})

/** revealSidebar makes the sidebar visible (the drawer on phones). */
export function revealSidebar(): void {
  if (narrow.value) ui.drawerOpen = true
  else if (ui.sidebarHidden) setSidebarHidden(false)
}

export function openProjectPicker(): void {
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
  if (narrow.value) ui.drawerOpen = false
  try {
    applyProjects(await call(Methods.ProjectsUse, { name: p.name, cwd: p.cwd }))
  } catch (e) {
    toast('warning', t('Could not mark the project as used: ', '无法标记项目为最近使用：') + errorMessage(e))
  }
}

export function openProjectForm(opts: { setup?: boolean; rename?: Project } = {}): void {
  sidebar.pickerOpen = false
  openLayer(ProjectForm, { setup: !!opts.setup, rename: opts.rename ? { name: opts.rename.name, cwd: opts.rename.cwd } : null })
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
  const v = await call(Methods.ProjectsRename, { name: ref.name, cwd: ref.cwd, newName })
  applyProjects(v)
  if (sameProject(workspace.project, ref)) selectProject({ name: newName, cwd: ref.cwd })
}

export async function pinProject(p: Project): Promise<void> {
  try {
    applyProjects(await call(Methods.ProjectsPin, { name: p.name, cwd: p.cwd, pinned: !p.pinned }))
  } catch (e) {
    toast('error', t('Project action failed: ', '项目操作失败：') + errorMessage(e))
  }
}

export function askDeleteProject(p: Project): void {
  sidebar.pickerOpen = false
  openLayer(ConfirmDialog, {
    title: t('Delete project?', '删除项目？'),
    message: t(`Only removes “${p.name}” from the list; no directory or session is deleted.`, `仅从列表中移除“${p.name}”，不会删除目录或会话。`),
    confirm: t('Delete', '删除'),
    run: async () => {
      try {
        applyProjects(await call(Methods.ProjectsDelete, { name: p.name, cwd: p.cwd }))
        toast('success', t('Project removed', '已移除项目'))
      } catch (e) {
        toast('error', t('Project action failed: ', '项目操作失败：') + errorMessage(e))
      }
    },
  })
}

// ---- sessions ----

export interface SessionTarget {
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
  return { logicalId: tab.logicalId, nativeDelete: info?.nativeDelete, deleteAll: info?.deleteAll, file: tab.snapshot?.meta.file || tab.file || info?.file || '', session: tab.session, title }
}

export function askRename(target: SessionTarget | null): void {
  if (!target) return
  if (!target.file && !target.logicalId) {
    toast('warning', t('This session is not saved yet (the file appears after the first message); it cannot be renamed', '该会话尚未保存到磁盘（发送第一条消息后才有会话文件），暂不能重命名'))
    return
  }
  openLayer(RenameDialog, { target })
}

export async function renameSession(target: SessionTarget, name: string): Promise<void> {
  await call(Methods.SessionsRename, target.logicalId ? {logicalId: target.logicalId, name} : { file: target.file, name })
  toast('success', t('Renamed', '已重命名'))
}

function askHide(logicalId: string, generation: number, message: string): void {
  openLayer(ConfirmDialog, {
    title: t('Hide this session?', '隐藏此会话？'), message, confirm: t('Hide', '隐藏'),
    run: async () => {
      if (generation !== connection.generation) return
      try {
        await call(Methods.SessionsHide, { logicalId })
        if (generation !== connection.generation) return
        const tab = sessions.tabs.find(t => t.logicalId === logicalId)
        if (tab) closeSession(tab.id)
      } catch (e) {
        if (generation === connection.generation) toast('error', t('Cannot hide this session: ', '无法隐藏会话：') + errorMessage(e))
      }
    },
  })
}

export function askDelete(target: SessionTarget | null): void {
  if (!target) return
  const generation = connection.generation
  const logical = daemon.info?.features?.includes('logicalSessionsV1') && target.logicalId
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
    askHide(logical, generation, t('The native history is kept.', '原生历史将保留。'))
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
  if (generation !== connection.generation || (force && !target.file)) return
  try {
    if (!target.file && !(target.logicalId && (target.nativeDelete || target.deleteAll) && daemon.info?.features?.includes('logicalSessionsV1'))) return
    const address = target.file ? { file: target.file } : { logicalId: target.logicalId, deleteAll: target.deleteAll }
    await call(Methods.SessionsDelete, force ? { ...address, force: true } : address)
  } catch (e) {
    if (generation !== connection.generation) return
    if (target.deleteAll && target.logicalId && isMoguError(e) && e.code === Codes.Unavailable) {
      daemon.historyVersion++
      switch (e.reason) {
        case 'hide_only':
          askHide(target.logicalId, generation, t('This Codex version cannot delete threads. Hide the session and keep its native history?', '此版本的 Codex 不支持删除线程。仅隐藏会话并保留原生历史？'))
          return
        case 'delete_referenced':
          askHide(target.logicalId, generation, t('A fork or attached thread still references this Codex session. Hide it and keep its native history?', '仍有分支或附属线程引用此 Codex 会话，无法删除。仅隐藏会话并保留原生历史？'))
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
      toast('warning', t('This session can only be hidden.', '该会话只能隐藏。'))
      daemon.historyVersion++
      return
    }
    if (isMoguError(e) && e.reason === 'logical_session_required' && daemon.info?.features?.includes('logicalSessionsV1')) {
      if (target.logicalId) {
        askHide(target.logicalId, generation, t('This session cannot be permanently deleted. Hide it from the list and keep its native history?', '无法永久删除此会话，仅从列表隐藏（保留原生历史）？'))
      } else {
        daemon.historyVersion++
        toast('warning', t('Refreshing the list; select the session again', '正在刷新列表，请重新选择会话'))
      }
      return
    }
    if (target.file && errorCode(e) === Codes.Busy && !force) {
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
  forgetSessionImages(target)
  forgetSession(target)
  toast('success', t('Session deleted', '已删除会话'))
}

export function openResume(): void {
  openLayer(ResumeDialog, { cwd: workspace.cwd })
}
