import { reactive, shallowRef } from 'vue'
import { once } from '@/lib/once'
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

export const logicalSessions = () => daemon.info?.features?.includes('logicalSessionsV1') === true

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

/** Only unknown_method turns off an optional capability. Other failures
 * leave the last values in place until a replacement event or reconnect. */
async function refresh<T>(
  support: 'projectsSupported' | 'usageSupported' | 'fastSupported',
  request: Promise<T>, apply: (value: T) => void, clear?: () => void,
) {
  try {
    apply(await request)
    daemon[support] = true
  } catch (e) {
    if (!isUnknownMethod(e)) return
    clear?.()
    daemon[support] = false
  } finally {
    if (support === 'projectsSupported') daemon.projectsLoaded = true
  }
}

/** applyProjects takes the list returned by any projects.* mutation. */
export function applyProjects(v: ProjectsResult): void {
  daemon.projects = v.projects ?? []
}

export const refreshProjects = () => refresh('projectsSupported', call(Methods.ProjectsList), applyProjects)
const applyUsage = (v: UsagePlans) => { daemon.usage = v.plans ?? [] }
const applyFast = (v: FastState | null) => { daemon.fast = v }

/** installDaemonStore wires events and ready hooks (idempotent). */
export const installDaemonStore = once(() => {
  onReady((info) => {
    if (info.features?.includes('logicalSessionsV1')) initialLive.value = null // discard pre-negotiation legacy handles
    daemon.info = info
    daemon.skew = info.now ? info.now - Date.now() : 0
    void refreshLive()
    void refreshProjects()
    void refresh('usageSupported', call(Methods.UsagePlans), applyUsage, () => applyUsage({ plans: [] }))
    void refresh('fastSupported', call(Methods.FastGet), applyFast, () => applyFast(null))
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
  onEvent(Events.SessionsLive, (v) => applyLive(v?.sessions ?? []))
  onEvent(Events.ProjectsChanged, (v) => applyProjects(v ?? { projects: [] }))
  onEvent(Events.UsageChanged, (v) => applyUsage(v ?? { plans: [] }))
  onEvent(Events.FastChanged, applyFast)
  onEvent(Events.SessionsChanged, () => { daemon.historyVersion++ })
})
