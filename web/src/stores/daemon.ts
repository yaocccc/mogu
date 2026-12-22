import { computed, reactive, shallowRef } from 'vue'
import { lookup } from './lookup'
import { once } from '@/lib/once'
import { patchDaemonPluginInfo } from '@/protocol/client'
import { Events, Methods } from '@/protocol/types'
import type { DaemonInfo, SpeedState, PluginCard, PluginFooter, PluginFooterDetail, PluginMeter, Project, ProjectsResult, SessionInfo } from '@/protocol/types'
import { call, connection, onEvent, onReady, onReset } from './connection'

/**
 * Daemon-wide shared state: info and clock skew, running sessions, the
 * project list and per-instance speed preferences.
 */
export const daemon = reactive({
  info: null as DaemonInfo | null,
  /** daemon clock minus browser clock, in ms (DaemonInfo.now at connect). */
  skew: 0,
  live: [] as SessionInfo[],
  loadingLive: false,
  projects: [] as Project[],
  projectsLoaded: false,

  speeds: new Map<string, SpeedState>(),
  /** Bumped on sessions.changed: history lists should reload. */
  historyVersion: 0,
})

/** The daemon's current time (Unix ms), for countdowns and reset times. */
export function daemonNow(): number {
  return Date.now() + daemon.skew
}

export function sameDaemonInstance(a: Pick<DaemonInfo, 'pid' | 'startedAt'> | null | undefined, b: Pick<DaemonInfo, 'pid' | 'startedAt'> | null | undefined): boolean {
  return !!a?.startedAt && a.startedAt === b?.startedAt && a.pid === b?.pid
}

const live = () => daemon.live
export const liveSession = lookup(live, s => s.session)
export const liveByLogicalId = lookup(live, s => s.logicalId)


// Index both spellings from the same snapshot. A null short name is
// ambiguous: only the qualified names can safely identify the plugin.
export const pluginCommands = computed(() => {
  const index = new Map<string, string | null>()
  const names = daemon.info?.pluginCommands
  if (connection.state !== 'open' || !Array.isArray(names)) return index
  for (const name of names) {
    if (typeof name !== 'string' || index.has(name) || !/^[a-z][a-zA-Z0-9_-]{0,31}\.[\p{L}\p{N}_-]{1,32}$/u.test(name)) continue
    const short = name.slice(name.indexOf('.') + 1)
    index.set(name, name)
    index.set(short, index.has(short) ? null : name)
  }
  return index
})

/** Valid sidebar items of a daemon's info. */
export function pluginSidebarOf(info: DaemonInfo | null | undefined): PluginCard[] {
  if (!info || !Array.isArray(info.pluginSidebar)) return []
  return info.pluginSidebar.filter(c => c && typeof c.id === 'string' && typeof c.title === 'string' && typeof c.text === 'string' && c.text !== '')
}

/**
 * The plugin sidebar footer of a daemon's info with its valid meters and
 * detail-only rows, or null when there is none (no plugin,
 * or nothing to show).
 */
export function pluginFooterOf(info: DaemonInfo | null | undefined): PluginFooter | null {
  const f = info?.pluginFooter
  if (!f || typeof f !== 'object' || typeof f.title !== 'string' || !Array.isArray(f.meters)) return null
  const meters = f.meters.filter((m): m is PluginMeter =>
    !!m && typeof m.label === 'string' && m.label !== '' && typeof m.percent === 'number' && Number.isFinite(m.percent))
  const details = (Array.isArray(f.details) ? f.details : []).filter((d): d is PluginFooterDetail =>
    !!d && typeof d.label === 'string' && d.label !== '' && typeof d.value === 'string')
  return meters.length || details.length ? { ...f, meters, details } : null
}

// Old completions and drafts must not silently become prompts after unload.
const previousPluginNames = new Set<string>()
export const wasPluginCommand = (name: string) => previousPluginNames.has(name)

// Keep the first snapshot distinct from later replacements, even an empty one.
export const initialLive = shallowRef<SessionInfo[] | null>(null)
let liveVersion = 0
function applyLive(list: SessionInfo[]) {
  liveVersion++
  daemon.live = list
  daemon.loadingLive = false
  initialLive.value ??= list
}

export async function refreshLive(): Promise<void> {
  const gen = connection.generation
  const version = ++liveVersion
  daemon.loadingLive = initialLive.value === null
  try {
    const v = await call(Methods.SessionsLive)
    if (version === liveVersion && gen === connection.generation && connection.state === 'open') applyLive(v.sessions ?? [])
  } catch {
    /* the next sessions.live event replaces it */
  } finally {
    if (version === liveVersion) daemon.loadingLive = false
  }
}

/** Keep the last values until a replacement event or reconnect. */
async function refresh<T>(
  request: Promise<T>, apply: (value: T) => void, done?: () => void,
) {
  const generation = connection.generation
  try {
    const value = await request
    if (generation !== connection.generation) return
    apply(value)
  } catch {
    // Keep the latest event value.
  } finally {
    if (generation === connection.generation) done?.()
  }
}

let projectsVersion = 0

/** applyProjects takes the list returned by any projects.* mutation. */
export function applyProjects(v: ProjectsResult): void {
  projectsVersion++
  daemon.projects = v.projects ?? []
}

export async function refreshProjects(): Promise<void> {
  const version = ++projectsVersion
  await refresh(
    call(Methods.ProjectsList),
    v => {
      if (version === projectsVersion) applyProjects(v)
    },
    () => { daemon.projectsLoaded = true },
  )
}

// List and set replies can arrive behind a newer change for the same instance.
export function applySpeed(v: SpeedState) {
  if (connection.state !== 'open') return
  const previous = daemon.speeds.get(v.backendId)
  if (!previous || v.revision > previous.revision) daemon.speeds.set(v.backendId, v)
}

/** installDaemonStore wires events and ready hooks (idempotent). */
export const installDaemonStore = once(() => {
  onReady((info) => {
    initialLive.value = null
    previousPluginNames.clear()
    daemon.info = info
    daemon.skew = info.now ? info.now - Date.now() : 0
    void refreshLive()
    void refreshProjects()
    daemon.speeds.clear()
    void refresh(call(Methods.SpeedList), states => states.forEach(applySpeed))
    daemon.historyVersion++
  })
  onReset(() => {
    liveVersion++
    projectsVersion++
    previousPluginNames.clear()
    daemon.info = null
    daemon.skew = 0
    daemon.live = []
    daemon.loadingLive = false
    initialLive.value = null
    daemon.projects = []
    daemon.projectsLoaded = false

    daemon.speeds.clear()
    daemon.historyVersion++
  })
  onEvent(Events.PluginsChanged, (v) => {
    if (connection.state === 'open' && daemon.info) patchDaemonPluginInfo(daemon.info, Events.PluginsChanged, v)
  })
  onEvent(Events.PluginCommandsChanged, (v) => {
    if (connection.state !== 'open' || !daemon.info) return
    for (const name of pluginCommands.value.keys()) previousPluginNames.add(name)
    patchDaemonPluginInfo(daemon.info, Events.PluginCommandsChanged, v)
  })
  onEvent(Events.PluginSidebarChanged, (v) => {
    if (connection.state === 'open' && daemon.info) patchDaemonPluginInfo(daemon.info, Events.PluginSidebarChanged, v)
  })
  onEvent(Events.SessionsLive, (v) => applyLive(v?.sessions ?? []))
  onEvent(Events.ProjectsChanged, (v) => applyProjects(v ?? { projects: [] }))
  onEvent(Events.SpeedChanged, applySpeed)
  onEvent(Events.SessionsChanged, () => { daemon.historyVersion++ })
})
