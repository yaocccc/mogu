import { computed, reactive, shallowRef } from 'vue'
import { lookup } from './lookup'
import { once } from '@/lib/once'
import { Events, Methods } from '@/protocol/types'
import type { DaemonInfo, FastState, PlanQuota, PluginCard, Project, ProjectsResult, SessionInfo, UsagePlans } from '@/protocol/types'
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

const live = () => daemon.live
export const liveSession = lookup(live, s => s.session)
export const liveByFile = lookup(live, s => s.file || undefined)
export const liveByLogicalId = lookup(live, s => s.logicalId)

export const supportsPlugins = () => daemon.info?.features?.includes('pluginsV1') === true
export const logicalSessions = () => daemon.info?.features?.includes('logicalSessionsV1') === true

// Like the plan itself, its placement follows the chat, not the browsed
// workspace. Only a plugin shows the plan: without a valid placement it is hidden.
export const planPlacement = computed<'' | 'sidebar' | 'floating'>(() => {
  const p = supportsPlugins() ? daemon.info?.planPlacement : undefined
  return p === 'sidebar' || p === 'floating' ? p : ''
})
export const floatingPlan = computed(() => planPlacement.value === 'floating')

// Index both spellings from the same snapshot. A null short name is
// ambiguous: only the qualified names can safely identify the plugin.
export const pluginCommands = computed(() => {
  const index = new Map<string, string | null>()
  const names = daemon.info?.pluginCommands
  if (connection.state !== 'open' || !supportsPlugins() || !Array.isArray(names)) return index
  for (const name of names) {
    if (typeof name !== 'string' || index.has(name) || !/^[a-z][a-z0-9_-]{0,31}\.[\p{L}\p{N}_-]{1,32}$/u.test(name)) continue
    const short = name.slice(name.indexOf('.') + 1)
    index.set(name, name)
    index.set(short, index.has(short) ? null : name)
  }
  return index
})

/** Valid sidebar items of a daemon's info; none on an older daemon. */
export function pluginSidebarOf(info: DaemonInfo | null | undefined): PluginCard[] {
  if (!info?.features?.includes('pluginsV1') || !Array.isArray(info.pluginSidebar)) return []
  return info.pluginSidebar.filter(c => c && typeof c.id === 'string' && typeof c.title === 'string' && typeof c.text === 'string' && c.text !== '')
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
  initialLive.value ??= list
}

export async function refreshLive(): Promise<void> {
  const gen = connection.generation
  const version = ++liveVersion
  try {
    const v = await call(Methods.SessionsLive)
    if (version === liveVersion && gen === connection.generation && connection.state === 'open') applyLive(v.sessions ?? [])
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
  const generation = connection.generation
  try {
    const value = await request
    if (generation !== connection.generation) return
    apply(value)
    daemon[support] = true
  } catch (e) {
    if (generation !== connection.generation || !isUnknownMethod(e)) return
    clear?.()
    daemon[support] = false
  } finally {
    if (generation === connection.generation && support === 'projectsSupported') daemon.projectsLoaded = true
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
    previousPluginNames.clear()
    daemon.info = info
    daemon.skew = info.now ? info.now - Date.now() : 0
    void refreshLive()
    void refreshProjects()
    void refresh('usageSupported', call(Methods.UsagePlans), applyUsage, () => applyUsage({ plans: [] }))
    void refresh('fastSupported', call(Methods.FastGet), applyFast, () => applyFast(null))
    daemon.historyVersion++
  })
  onReset(() => {
    liveVersion++
    previousPluginNames.clear()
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
  onEvent(Events.PluginCommandsChanged, (v) => {
    if (connection.state !== 'open' || !daemon.info || !supportsPlugins()) return
    for (const name of pluginCommands.value.keys()) previousPluginNames.add(name)
    daemon.info.pluginCommands = v?.commands ?? []
  })
  onEvent(Events.PluginSidebarChanged, (v) => {
    if (connection.state !== 'open' || !daemon.info || !supportsPlugins()) return
    daemon.info.pluginSidebar = Array.isArray(v?.items) ? v.items : []
  })
  onEvent(Events.PluginPlanChanged, (v) => {
    if (connection.state !== 'open' || !daemon.info || !supportsPlugins()) return
    daemon.info.planPlacement = v?.placement ?? ''
  })
  onEvent(Events.SessionsLive, (v) => applyLive(v?.sessions ?? []))
  onEvent(Events.ProjectsChanged, (v) => applyProjects(v ?? { projects: [] }))
  onEvent(Events.UsageChanged, (v) => applyUsage(v ?? { plans: [] }))
  onEvent(Events.FastChanged, applyFast)
  onEvent(Events.SessionsChanged, () => { daemon.historyVersion++ })
})
