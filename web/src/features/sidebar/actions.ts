import { reactive } from 'vue'
import { Codes, Methods } from '@/protocol/types'
import type { Project, ProjectRef } from '@/protocol/types'
import { errorCode, errorMessage } from '@/protocol/errors'
import { call } from '@/stores/connection'
import { applyProjects, daemon } from '@/stores/daemon'
import { closeTab, sessions } from '@/stores/sessions'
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
  file: string
  session?: string
  title: string
}

export function tabTarget(tab: Tab | null | undefined, title: string): SessionTarget | null {
  if (!tab) return null
  return { file: tab.snapshot?.meta.file || tab.file, session: tab.session, title }
}

export function askRename(target: SessionTarget | null): void {
  if (!target) return
  if (!target.file) {
    toast('warning', t('This session is not saved yet (the file appears after the first message); it cannot be renamed', '该会话尚未保存到磁盘（发送第一条消息后才有会话文件），暂不能重命名'))
    return
  }
  openLayer(RenameDialog, { target })
}

export async function renameSession(target: SessionTarget, name: string): Promise<void> {
  await call(Methods.SessionsRename, { file: target.file, name })
  toast('success', t('Renamed', '已重命名'))
}

export function askDelete(target: SessionTarget | null): void {
  if (!target) return
  if (!target.file) {
    toast('warning', t('This session is not saved yet, so there is no history to delete; close the tab instead', '该会话尚未保存到磁盘，无可删除的历史；可直接关闭标签'))
    return
  }
  openLayer(ConfirmDialog, {
    title: t('Delete session?', '删除会话？'),
    message: t(`“${target.title}” and its file are deleted permanently.`, `将永久删除“${target.title}”及其会话文件。`),
    confirm: t('Delete', '删除'),
    run: () => deleteSession(target, false),
  })
}

export async function deleteSession(target: SessionTarget, force: boolean): Promise<void> {
  try {
    await call(Methods.SessionsDelete, force ? { file: target.file, force: true } : { file: target.file })
  } catch (e) {
    if (errorCode(e) === Codes.Busy && !force) {
      openLayer(ConfirmDialog, {
        title: t('Session is running', '会话正在运行'),
        message: t('Deleting stops the running task first. Force delete?', '删除会先中止正在运行的任务。确定强制删除？'),
        confirm: t('Force delete', '强制删除'),
        run: () => deleteSession(target, true),
      })
      return
    }
    toast('error', t('Delete failed: ', '删除失败：') + errorMessage(e))
    return
  }
  for (const tab of [...sessions.tabs]) if (tab.file === target.file || (target.session && tab.session === target.session)) closeTab(tab.id)
  toast('success', t('Session deleted', '已删除会话'))
}

export function openResume(): void {
  openLayer(ResumeDialog, { cwd: workspace.cwd })
}
