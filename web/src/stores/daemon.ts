import { reactive, shallowRef } from 'vue'
import { Events, Methods } from '@/protocol/types'
import type { DaemonInfo, FastState, PlanQuota, Project, ProjectsResult, SessionInfo, UsagePlans } from '@/protocol/types'
import { isUnknownMethod } from '@/protocol/errors'
import { call, connection, onEvent, onReady, onReset } from './connection'

/**
 * Daemon-wide shared state: info and clock skew, running sessions, the
 * project list, plan usage and Fastmode. Lists are replaced as a whole, as
 * the daemon sends them.
 */
export const daemon = reactive({
  info: null as DaemonInfo | null,
  /** daemon clock minus browser clock, in ms (DaemonInfo.now at connect). */
  skew: 0,
  live: [] as SessionInfo[],
  projects: [] as Project[],
  projectsLoaded: false,
  /** false on an older daemon without projects.*: the directory is the project. */
  projectsSupported: true,
  usage: [] as PlanQuota[],
  usageSupported: true,
  fast: null as FastState | null,
  fastSupported: true,
  /** Bumped on sessions.changed: history lists should reload. */
  historyVersion: 0,
})

/** The daemon's current time (Unix ms), for countdowns and reset times. */
export function daemonNow(): number {
  return Date.now() + daemon.skew
}

export function liveSession(handle: string): SessionInfo | undefined {
  return daemon.live.find((s) => s.session === handle)
}

export function liveByFile(file: string): SessionInfo | undefined {
  return file ? daemon.live.find((s) => s.file === file) : undefined
}

// Keep the first snapshot distinct from later replacements, even an empty one.
export const initialLive = shallowRef<SessionInfo[] | null>(null)
function applyLive(list: SessionInfo[]) {
  daemon.live = list
  initialLive.value ??= list
}

export async function refreshLive(): Promise<void> {
  const gen = connection.generation
  try {
    const v = await call(Methods.SessionsLive)
    if (gen === connection.generation) applyLive(v.sessions ?? [])
  } catch {
    /* the next sessions.live event replaces it */
  }
}

export async function refreshProjects(): Promise<void> {
  try {
    const v = await call(Methods.ProjectsList)
    daemon.projects = v.projects ?? []
    daemon.projectsSupported = true
  } catch (e) {
    if (isUnknownMethod(e)) daemon.projectsSupported = false
  } finally {
    daemon.projectsLoaded = true
  }
}

/** applyProjects takes the list returned by any projects.* mutation. */
export function applyProjects(v: ProjectsResult): void {
  daemon.projects = v.projects ?? []
}

async function refreshUsage() {
  try {
    const v = await call(Methods.UsagePlans)
    daemon.usage = v.plans ?? []
    daemon.usageSupported = true
  } catch (e) {
    if (isUnknownMethod(e)) {
      daemon.usage = []
      daemon.usageSupported = false
    }
  }
}

async function refreshFast() {
  try {
    daemon.fast = await call(Methods.FastGet)
    daemon.fastSupported = true
  } catch (e) {
    if (isUnknownMethod(e)) {
      daemon.fast = null
      daemon.fastSupported = false
    }
  }
}

let installed = false

/** installDaemonStore wires events and ready hooks (idempotent). */
export function installDaemonStore(): void {
  if (installed) return
  installed = true
  onReady((info) => {
    if (info.features?.includes('logicalSessionsV1')) initialLive.value = null // discard pre-negotiation legacy handles
    daemon.info = info
    daemon.skew = info.now ? info.now - Date.now() : 0
    void refreshLive()
    void refreshProjects()
    void refreshUsage()
    void refreshFast()
    daemon.historyVersion++
  })
  onReset(() => {
    daemon.info = null
    daemon.skew = 0
    daemon.live = []
    initialLive.value = null
    daemon.projects = []
    daemon.projectsLoaded = false
    daemon.projectsSupported = true
    daemon.usage = []
    daemon.fast = null
    daemon.historyVersion++
  })
  onEvent(Events.SessionsLive, (v) => {
    applyLive(v?.sessions ?? [])
  })
  onEvent(Events.ProjectsChanged, (v) => applyProjects(v ?? { projects: [] }))
  onEvent(Events.UsageChanged, (v: UsagePlans) => {
    daemon.usage = v?.plans ?? []
  })
  onEvent(Events.FastChanged, (v) => {
    daemon.fast = v
  })
  onEvent(Events.SessionsChanged, () => {
    daemon.historyVersion++
  })
}
