import { computed, reactive, shallowReactive, shallowRef, watch } from 'vue'
import { baseName, oneLine, trimDir } from '@/lib/format'
import { once } from '@/lib/once'
import { registerTestReset } from '@/lib/testReset'
import type { Project, ProjectRef } from '@/protocol/types'
import { daemon, initialLive } from './daemon'
import { loadPref, savePref } from './prefs'
import { onReset, type call } from './connection'

/**
 * The selected project is client state: each page chooses its own, and
 * choosing one here does not change other clients. `cwd` is the directory
 * new sessions start in; without projects it is the daemon's default.
 */
export const workspace = reactive({
  project: null as ProjectRef | null,
  cwd: '',
})

// Only the conversation follows an Active click. Keep the selected host's
// metadata while a different host owns the chat RPC connection.
function sidebarData() {
  return {
    info: daemon.info, live: daemon.live, loaded: initialLive.value !== null,
    skew: daemon.skew,
    projects: daemon.projects, projectsLoaded: daemon.projectsLoaded,
    historyVersion: daemon.historyVersion,
  }
}
export const pinned = shallowRef<(ReturnType<typeof sidebarData> & { url: string; hasDraft: boolean; call?: typeof call }) | null>(null)
export const browsing = computed(() => pinned.value ?? sidebarData())
export function pinWorkspace(url: string, hasDraft: boolean) {
  pinned.value = shallowReactive({ url, hasDraft, ...sidebarData() })
}

export function workspaceNow() {
  return Date.now() + browsing.value.skew
}

/** The saved project of a directory, else the directory's own name. */
export function projectName(cwd: string, projects = daemon.projects): string {
  return oneLine(projects.find((p) => trimDir(p.cwd) === trimDir(cwd))?.name) || oneLine(baseName(cwd))
}

export function chatCwd(): string {
  return pinned.value ? daemon.info?.defaultCwd ?? '' : workspace.cwd
}

export function sameProject(a: ProjectRef | null | undefined, b: Project | ProjectRef | null | undefined): boolean {
  return !!a && !!b && a.name === b.name && a.cwd === b.cwd
}

/** Only the name and directory identify a project on the wire and on disk. */
export const projectRef = ({ name, cwd }: ProjectRef): ProjectRef => ({ name, cwd })

/** selectProject chooses a project for this page (and remembers it per daemon). */
export function selectProject(p: ProjectRef | null): void {
  workspace.project = p ? projectRef(p) : null
  workspace.cwd = p?.cwd || daemon.info?.defaultCwd || ''
  savePref('project', workspace.project, 'daemon')
}

/** setCwd uses a directory without a project. */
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
  if (cur && list.some((p) => sameProject(cur, p))) {
    workspace.cwd = cur.cwd
    return
  }
  const byDir = cur ? list.find((p) => p.cwd === cur.cwd) : undefined
  if (byDir) return selectProject(byDir)
  const saved = loadPref<ProjectRef | null>('project', null, 'daemon')
  const remembered = saved ? list.find((p) => sameProject(saved, p)) : undefined
  if (remembered || list.length) selectProject(remembered ?? list[0])
  else setCwd(daemon.info?.defaultCwd || workspace.cwd)
}

export const installWorkspaceStore = once(() => {
  watch(
    () => [daemon.projects, daemon.projectsLoaded, daemon.info] as const,
    () => {
      if (!pinned.value && daemon.info && daemon.projectsLoaded) reconcileWorkspace()
    },
  )
  onReset(() => { if (!pinned.value) setCwd('') })
})

registerTestReset(() => {
  pinned.value = null
  workspace.project = null
  workspace.cwd = ''
})
