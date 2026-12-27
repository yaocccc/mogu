import { computed, reactive, shallowRef } from 'vue'
import { oneLine } from '@/lib/format'
import { once } from '@/lib/once'
import { patchDaemonPluginInfo } from '@/protocol/client'
import { Events, Methods } from '@/protocol/types'
import type { BackendIdentity, DaemonInfo, InboxSnapshot, PluginCard, PluginFooter, PluginFooterDetail, PluginMeter, Project, ProjectsResult, SessionInfo, SessionsLive } from '@/protocol/types'
import { call, connection, onEvent, onReady, onReset } from './connection'

/**
 * Daemon-wide shared state: info and clock skew, running sessions, the
 * project list.
 */
export const daemon = reactive({
  info: null as DaemonInfo | null,
  /** daemon clock minus browser clock, in ms (DaemonInfo.now at connect). */
  skew: 0,
  live: [] as SessionInfo[],
  loadingLive: false,
  projects: [] as Project[],
  projectsLoaded: false,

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

export const liveSession = (id: string) => (id ? daemon.live.find(s => s.session === id) : undefined)
export const liveByLogicalId = (id: string) => (id ? daemon.live.find(s => s.logicalId === id) : undefined)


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

/** Resolve the owning backend instance ID of a session without inspecting models. */
export function ownerBackendOf(s: { source?: string; backendId?: string } | null | undefined): string {
  if (s?.source && s.source !== 'mixed') return s.source
  if (s?.backendId && s.backendId !== 'mixed') return s.backendId
  return ''
}

/** Look up presentation-only backend identity strictly within one daemon's info. */
export function backendIdentityOf(info: DaemonInfo | null | undefined, id: string | undefined): BackendIdentity | null {
  if (!id || id === 'mixed') return null
  const map = info?.backends
  if (!map || typeof map !== 'object' || !Object.hasOwn(map, id)) return null
  const entry = map[id]
  return entry && typeof entry === 'object' ? entry : null
}

/** Accessible hover detail for a backend instance (disambiguates instances sharing one logo). */
export function backendTooltipOf(id: string, identity: BackendIdentity | null): string {
  if (!id && !identity) return ''
  const name = oneLine(identity?.name || id)
  const short = oneLine(identity?.short || '')
  if (!name) return short
  if (short && short !== name) return `${name} (${short})`
  return name
}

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
// The two projections come from the same frame and share the same
// push-before-reply and connection-generation fences.
export const inbox = shallowRef<InboxSnapshot>()

// Session metadata can change without a board change. Keep unchanged
// snapshots stable so list sorting and the selected preview don't rerun.
export function inboxSnapshot(prev?: InboxSnapshot, next?: InboxSnapshot) {
  if (!prev || !next || prev.items.length !== next.items.length) return next
  for (let i = 0; i < next.items.length; i++) {
    const a = prev.items[i], b = next.items[i]
    if (a.logicalId !== b.logicalId || a.session !== b.session || a.kind !== b.kind || a.at !== b.at ||
      a.version !== b.version || a.read !== b.read || a.readOnly !== b.readOnly || a.summary !== b.summary ||
      a.title !== b.title || a.cwd !== b.cwd || a.projectCwd !== b.projectCwd || a.backendId !== b.backendId) return next
  }
  return prev
}

let liveVersion = 0
function applyLive({ sessions: list = [], inbox: board }: SessionsLive) {
  liveVersion++
  inbox.value = inboxSnapshot(inbox.value, board)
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
    if (version === liveVersion && gen === connection.generation && connection.state === 'open') applyLive(v)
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

/** installDaemonStore wires events and ready hooks (idempotent). */
export const installDaemonStore = once(() => {
  onReady((info) => {
    initialLive.value = null
    previousPluginNames.clear()
    daemon.info = info
    daemon.skew = info.now ? info.now - Date.now() : 0
    void refreshLive()
    void refreshProjects()
    daemon.historyVersion++
  })
  onReset(() => {
    liveVersion++
    projectsVersion++
    previousPluginNames.clear()
    daemon.info = null
    daemon.skew = 0
    daemon.live = []
    inbox.value = undefined
    daemon.loadingLive = false
    initialLive.value = null
    daemon.projects = []
    daemon.projectsLoaded = false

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
  onEvent(Events.SessionsLive, applyLive)
  onEvent(Events.ProjectsChanged, (v) => applyProjects(v ?? { projects: [] }))
  onEvent(Events.SessionsChanged, () => { daemon.historyVersion++ })
})
