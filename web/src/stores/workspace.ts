import { reactive, watch } from 'vue'
import { once } from '@/lib/once'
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

/** Only the name and directory identify a project on the wire and on disk. */
export const projectRef = ({ name, cwd }: ProjectRef): ProjectRef => ({ name, cwd })

/** selectProject chooses a project for this page (and remembers it per daemon). */
export function selectProject(p: ProjectRef | null): void {
  workspace.project = p ? projectRef(p) : null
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
  if (remembered || list.length) selectProject(remembered ?? list[0])
  else setCwd(daemon.info?.defaultCwd || workspace.cwd)
}

export const installWorkspaceStore = once(() => {
  watch(
    () => [daemon.projects, daemon.projectsLoaded, daemon.info] as const,
    () => {
      if (daemon.info && daemon.projectsLoaded) reconcileWorkspace()
    },
  )
  onReset(() => setCwd(''))
})
