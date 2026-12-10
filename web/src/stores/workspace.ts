import { reactive, watch } from 'vue'
import type { Project, ProjectRef } from '@/protocol/types'
import { daemon } from './daemon'
import { loadPref, savePref } from './prefs'
import { onReset } from './connection'

/**
 * The selected project is client state: each page chooses its own, and
 * choosing one here does not change other clients. `cwd` is the directory
 * new sessions start in; without projects it is the daemon's default.
 */
export const workspace = reactive({
  project: null as ProjectRef | null,
  cwd: '',
})

function same(a: ProjectRef | null, b: Project | ProjectRef): boolean {
  return !!a && a.name === b.name && a.cwd === b.cwd
}

/** selectProject chooses a project for this page (and remembers it per daemon). */
export function selectProject(p: ProjectRef | null): void {
  workspace.project = p ? { name: p.name, cwd: p.cwd } : null
  workspace.cwd = p?.cwd || daemon.info?.defaultCwd || ''
  savePref('project', workspace.project, 'daemon')
}

/** setCwd uses a directory without a project (older daemons). */
export function setCwd(cwd: string): void {
  workspace.project = null
  workspace.cwd = cwd
}

/**
 * reconcile keeps the selection valid when the list changes: the same
 * name+directory, else the same directory, else the remembered project,
 * else the most recently used one (the daemon's first entry).
 */
export function reconcileWorkspace(): void {
  const list = daemon.projects
  const cur = workspace.project
  if (cur && list.some((p) => same(cur, p))) {
    workspace.cwd = cur.cwd
    return
  }
  const byDir = cur ? list.find((p) => p.cwd === cur.cwd) : undefined
  if (byDir) return selectProject(byDir)
  const saved = loadPref<ProjectRef | null>('project', null, 'daemon')
  const remembered = saved ? list.find((p) => same(saved, p)) : undefined
  if (remembered) return selectProject(remembered)
  if (list.length > 0) return selectProject(list[0])
  workspace.project = null
  workspace.cwd = daemon.info?.defaultCwd || workspace.cwd
}

let installed = false
export function installWorkspaceStore(): void {
  if (installed) return
  installed = true
  watch(
    () => [daemon.projects, daemon.projectsLoaded, daemon.info] as const,
    () => {
      if (daemon.info && daemon.projectsLoaded) reconcileWorkspace()
    },
  )
  onReset(() => {
    workspace.project = null
    workspace.cwd = ''
  })
}
