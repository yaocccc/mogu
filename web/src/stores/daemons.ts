import { reactive, shallowReactive, watch } from 'vue'
import { once } from '@/lib/once'
import { finite, obj, str } from '@/lib/values'
import { patchDaemonPluginInfo, reachable, type ClientState } from '@/protocol/client'
import { LocalCodes, MoguError, errorMessage } from '@/protocol/errors'
import { Events, Methods, Phases, Statuses, type DaemonInfo, type SessionInfo } from '@/protocol/types'
import { readJSON, removeKey, renamePrefix, storageKey, writeJSON } from '@/lib/storage'
import { autoName, healthURL, isBlockedByPage, portOf } from '@/lib/daemonurl'
import { isAllowedDaemonURL, isDeviceCredential } from '@/protocol/auth'
import { t } from '@/lib/i18n'
import { attachClient, connect, connection, disconnect, newClient, normalizeURL, onReady, tryNormalizeURL } from './connection'
import { daemon } from './daemon'
import { pinWorkspace, pinned, reconcileWorkspace, setCwd } from './workspace'
import { activeTab, hasWorkspaceDraft, showHome, parkActive } from './sessions'
import { ActiveCache } from './activeCache'
import { activeHosts, checkInstance, refreshParkedTitles, updateParked, workKey, type ParkedList, type ParkedRow } from './active'
import { closeAllLayers, closeInspector, revealSidebar, toast, ui } from './ui'

/**
 * One foreground workspace; other visited daemons have independent live
 * feeds. On a switch only the foreground stores are saved and reset.
 * Views, drafts and project preferences are kept per daemon address.
 *
 * A daemon is usable only after pairing (protocol/auth.ts, lib/pairing.ts):
 * the daemon host opens a pairing window, this page presents its PIN and
 * the host approves the check code both show. The page then holds its own
 * device credential; it never holds the daemon's master token.
 *
 * Storage (localStorage unless noted):
 *   mogu.web.v1:daemons                 { v: 1, current, profiles: DaemonProfile[] } — never a secret
 *   mogu.web.v1:daemon-credential:<id>  { url, credential }, saved on pairing
 *   sessionStorage, same key             { url, credential } for legacy pairings or storage fallback
 *   mogu.web.v1:daemon:<url>:…          per-daemon preferences (views and drafts, project)
 * Tokens kept by earlier versions (daemon-token:<id>) are deleted unread;
 * their profiles are marked `legacy` until paired again.
 */

export interface DaemonProfile {
  id: string
  /** Normalized WebSocket URL, never with a secret. Unique in the list. */
  url: string
  /** The user's name for it; '' = automatic (autoName). */
  name: string
  /** Whether this profile has a persistent pairing rather than a legacy or fallback tab pairing. */
  remember: boolean
  /** Opt in to observing this pairing on the next page load. */
  followAtStartup?: boolean
  /** Last known daemon.info host name and version. */
  hostname: string
  version: string
  /** Last switch to it (ms). */
  lastUsed: number
  /** The daemon's id for this browser (not a secret), '' before pairing. */
  deviceId: string
  /** Saved by an earlier version with a token: must be paired again. */
  legacy: boolean
}

/**
 * What is known about a daemon that is not the live connection (a probe),
 * or why the live connection failed.
 */
// rejected: the daemon closed with 4401 (credential not accepted, a hint
// only). handshake-failed: HTTP answers, but no encrypted connection.
export type DaemonStatus = 'checking' | 'online' | 'offline' | 'rejected' | 'handshake-failed' | 'incompatible' | 'needs-pairing' | 'insecure'

/** retryable: worth dialing again; the saved credential is never touched. */
const retryable = (s: DaemonStatus) => s === 'offline' || s === 'handshake-failed'

export interface DaemonCheck {
  status: DaemonStatus
  /** Running sessions that are working (or starting) / waiting for an answer. */
  working: number
  waiting: number
  info?: DaemonInfo
}

export const daemons = reactive({
  profiles: [] as DaemonProfile[],
  /** The user's workspace; Active can show a chat from another daemon. */
  current: '',
  /** The profile before the last switch, for "back". */
  previous: '',
  /** A switch in progress (profile id). */
  switching: '',
  /** Why the last switch failed (shown by the connect screen). */
  failure: null as { id: string; status: DaemonStatus; message: string } | null,
  /** The switcher panel is open. */
  panel: false,
  /** Bumped to ask the panel to show the pairing form (for a profile, or a new daemon). */
  pairRequest: { id: '', n: 0 },
  /**
   * A pairing link opened with this page (#daemon=…&pin=…), waiting for the
   * user to confirm it in the pairing form. Memory only; taken by the form.
   */
  pairLink: null as { daemon: string; pin: string } | null,
  /** The page was opened with an old #url=…&token=… link, which is ignored. */
  legacyLink: false,
})

const LIST_KEY = storageKey('daemons')
const credentialKey = (id: string) => storageKey('daemon-credential', id)
/** Where earlier versions kept a master token per profile: deleted unread. */
const OLD_PROFILE_TOKEN = (id: string) => storageKey('daemon-token', id)
/** The single target of earlier versions (migrated into the list, without its token). */
const OLD_TARGET = storageKey('target')
const OLD_TOKEN = storageKey('token')

function newId(): string {
  const r = new Uint32Array(2)
  try {
    crypto.getRandomValues(r)
  } catch {
    r[0] = Math.floor(Math.random() * 2 ** 32)
    r[1] = Date.now()
  }
  return 'd' + r[0].toString(36) + r[1].toString(36)
}

function makeProfile(url: string, over: Partial<DaemonProfile> = {}): DaemonProfile {
  return {
    id: over.id ?? newId(),
    url,
    name: over.name ?? '',
    remember: over.remember ?? false,
    ...(over.followAtStartup !== undefined ? { followAtStartup: over.followAtStartup } : {}),
    hostname: over.hostname ?? '',
    version: over.version ?? '',
    lastUsed: over.lastUsed ?? 0,
    deviceId: over.deviceId ?? '',
    legacy: over.legacy ?? false,
  }
}

function clean(v: unknown): DaemonProfile | null {
  const o = obj(v)
  if (!o || typeof o.id !== 'string' || !o.id || typeof o.url !== 'string') return null
  const url = tryNormalizeURL(o.url)
  if (!url) return null
  return makeProfile(url, {
    id: o.id,
    name: str(o.name).trim(),
    remember: o.remember === true,
    followAtStartup: o.followAtStartup === true,
    hostname: str(o.hostname),
    version: str(o.version),
    lastUsed: finite(o.lastUsed) ?? 0,
    deviceId: str(o.deviceId),
    legacy: o.legacy === true,
  })
}

// On disk `current` is the last verified target, not this tab's pending selection.
function save(verified?: string, invalidated?: string): void {
  const previous = readJSON<{ current?: string } | null>(LIST_KEY, null)?.current
  const current = verified ?? (previous && previous !== invalidated && profileById(previous) ? previous : '')
  writeJSON(LIST_KEY, { v: 1, current, profiles: daemons.profiles })
}

// ---- device credentials ----

// Profile IDs survive address edits, including those made in another tab.
// Never combine a credential from shared storage with a different endpoint.
export function credentialOf(id: string): string {
  const url = profileById(id)?.url
  if (!url) return ''
  for (const area of ['session', 'local'] as const) {
    const saved = obj(readJSON<unknown>(credentialKey(id), null, area))
    if (saved?.url === url && isDeviceCredential(saved.credential)) return saved.credential
  }
  return ''
}

// A session-only credential (including one left in this tab after a
// different tab changed the pairing) must not enable background startup.
export function canFollowAtStartup(p: DaemonProfile): boolean {
  if (!p.remember || p.legacy || !isAllowedDaemonURL(p.url)) return false
  const saved = obj(readJSON<unknown>(credentialKey(p.id), null))
  return saved?.url === p.url && isDeviceCredential(saved.credential) && saved.credential === credentialOf(p.id)
}

// Older remembered credentials and profiles shared localStorage. Bind them
// once at load, only while the saved pairing still matches. An old tab-only
// string has no reliable address after edits by another tab; pair again.
function migrateCredential(p: DaemonProfile): void {
  const key = credentialKey(p.id)
  if (isDeviceCredential(readJSON<unknown>(key, null, 'session'))) removeKey(key, 'session')
  const credential = readJSON<unknown>(key, null)
  if (!isDeviceCredential(credential) || !p.remember || !p.deviceId) return
  const profiles = obj(readJSON<unknown>(LIST_KEY, null))?.profiles
  if (!Array.isArray(profiles)) return
  const matches = profiles.map(clean).filter(q => q?.id === p.id)
  const saved = matches[0]
  if (matches.length === 1 && saved?.remember && saved.url === p.url && saved.deviceId === p.deviceId) {
    writeJSON(key, { url: p.url, credential })
  }
}

/** isPaired: this browser holds a device credential for the profile. */
export function isPaired(id: string): boolean {
  return !!credentialOf(id)
}

/** forgetCredential drops the profile's device credential from both storages. */
export function forgetCredential(id: string): void {
  forgetHost(id)
  removeKey(credentialKey(id))
  removeKey(credentialKey(id), 'session')
  const p = profileById(id)
  if (p && (p.remember || p.deviceId)) {
    p.remember = false
    p.followAtStartup = false
    p.deviceId = ''
    save()
  }
}

// ---- the list ----

export function profileById(id: string): DaemonProfile | undefined {
  return daemons.profiles.find((p) => p.id === id)
}

export function profileByURL(url: string): DaemonProfile | undefined {
  const u = tryNormalizeURL(url)
  return daemons.profiles.find((p) => p.url === u)
}

export function chatId(): string {
  return pinned.value ? profileByURL(connection.url)?.id ?? '' : daemons.current
}

export function currentProfile(): DaemonProfile | undefined {
  return profileById(daemons.current)
}

/** The list as shown: the current one first, then most recently used. */
export function sortedProfiles(): DaemonProfile[] {
  return [...daemons.profiles].sort((a, b) => (a.id === daemons.current ? -1 : b.id === daemons.current ? 1 : b.lastUsed - a.lastUsed))
}

/**
 * profileLabel is the name shown for a profile: its own name, else
 * "localhost" / the host name / the address host. When two profiles would
 * show the same name, the port tells them apart.
 */
export function profileLabel(p: DaemonProfile, all: readonly DaemonProfile[] = daemons.profiles): string {
  const base = (q: DaemonProfile) => q.name || autoName(q.url, q.hostname) || q.url
  const name = base(p)
  const twins = all.filter((q) => q.id !== p.id && base(q) === name)
  if (!twins.length || p.name) return name
  return name + ':' + portOf(p.url)
}

/**
 * loadDaemons reads the list. The single address kept by earlier versions
 * becomes the first profile. Tokens of earlier versions are deleted without
 * being read; those profiles must be paired again.
 */
export function loadDaemons(): void {
  clearHosts()
  restoreOnReady = true
  installReadyHook()
  const raw = obj(readJSON<unknown>(LIST_KEY, null))
  const list = Array.isArray(raw?.profiles) ? raw.profiles.map(clean) : null
  const seen = new Set<string>()
  daemons.profiles = (list ?? []).filter((p): p is DaemonProfile => {
    if (!p || seen.has(p.url)) return false
    seen.add(p.url)
    return true
  })
  const cur = str(raw?.current)
  daemons.current = profileById(cur) ? cur : ''
  let changed = false
  const oldURL = readJSON<unknown>(OLD_TARGET, '')
  if (!list && typeof oldURL === 'string' && oldURL) {
    const url = tryNormalizeURL(oldURL)
    if (url) {
      const p = makeProfile(url, { lastUsed: Date.now(), legacy: true })
      daemons.profiles = [p]
      daemons.current = p.id
    }
    changed = true
  }
  for (const p of daemons.profiles) {
    migrateCredential(p)
    if (p.followAtStartup && !canFollowAtStartup(p)) {
      p.followAtStartup = false
      changed = true
    }
    const had = readJSON<unknown>(OLD_PROFILE_TOKEN(p.id), '') || readJSON<unknown>(OLD_PROFILE_TOKEN(p.id), '', 'session')
    if (had) {
      removeKey(OLD_PROFILE_TOKEN(p.id))
      removeKey(OLD_PROFILE_TOKEN(p.id), 'session')
      if (!isPaired(p.id) && !p.legacy) {
        p.legacy = true
        p.remember = false
        changed = true
      }
    }
  }
  removeKey(OLD_TARGET)
  removeKey(OLD_TOKEN)
  removeKey(OLD_TOKEN, 'session')
  if (changed) save(!list ? daemons.current : undefined)
}

export interface ProfileInput {
  url: string
  name?: string
}

/** addProfile saves a daemon address (not yet paired); it fails when the address is already saved. */
export function addProfile(input: ProfileInput): DaemonProfile {
  const url = normalizeURL(input.url)
  if (profileByURL(url)) throw new Error('duplicate')
  const p = makeProfile(url, { name: (input.name ?? '').trim() })
  daemons.profiles.push(p)
  save()
  return p
}

/**
 * updateProfile renames a saved daemon or changes its address. A new
 * address moves its saved drafts and project with it, and drops the device
 * credential: it belongs to the daemon at the old address.
 */
export function updateProfile(id: string, input: ProfileInput & { followAtStartup?: boolean }): DaemonProfile {
  const p = profileById(id)
  if (!p) throw new Error('unknown daemon')
  const url = normalizeURL(input.url)
  const other = profileByURL(url)
  if (other && other.id !== id) throw new Error('duplicate')
  const moved = url !== p.url
  if (moved) {
    renamePrefix(storageKey('daemon', p.url) + ':', storageKey('daemon', url) + ':')
    leaveProfile(id)
    forgetCredential(id)
    p.url = url
    p.hostname = ''
    p.version = ''
  }
  if (input.name !== undefined) p.name = input.name.trim()
  if (input.followAtStartup !== undefined) p.followAtStartup = input.followAtStartup && canFollowAtStartup(p)
  save(undefined, moved ? id : undefined)
  return p
}

export interface PairedInput {
  url: string
  credential: string
  deviceId: string
  /** Only for a new profile; an existing one keeps its name. */
  name?: string
}

/**
 * addPairedDaemon keeps the credential of a finished pairing: the profile
 * with that address gets it (a new one is added). It does not connect or
 * switch; the caller may switchTo the returned profile.
 */
export function addPairedDaemon(input: PairedInput): DaemonProfile {
  if (!isDeviceCredential(input.credential)) throw new Error('invalid credential')
  const url = normalizeURL(input.url)
  if (!isAllowedDaemonURL(url)) throw new Error('insecure address')
  const p = profileByURL(url) ?? addProfile({ url, name: input.name })
  const key = credentialKey(p.id)
  const saved = { url, credential: input.credential }
  // Web Storage writes are best effort. Never switch with an old credential
  // if the browser rejects the new one. Keep tab-only fallback explicit.
  writeJSON(key, saved)
  const stored = obj(readJSON<unknown>(key, null))
  const persisted = stored?.url === url && stored.credential === input.credential
  if (persisted) removeKey(key, 'session')
  else writeJSON(key, saved, 'session')
  if (credentialOf(p.id) !== input.credential) return p

  forgetHost(p.id)
  p.remember = persisted
  if (!persisted) p.followAtStartup = false
  p.deviceId = input.deviceId
  p.legacy = false
  if (daemons.failure?.id === p.id) daemons.failure = null
  save()
  const profiles = obj(readJSON<unknown>(LIST_KEY, null))?.profiles
  if (!Array.isArray(profiles) || !profiles.some(q => q?.id === p.id && q.url === url && q.deviceId === p.deviceId)) {
    p.remember = false
    p.followAtStartup = false
    writeJSON(key, saved, 'session')
  }
  if (!p.remember) removeKey(key)
  return p
}

/** removeProfile forgets a daemon, its credential and the drafts saved for it here. */
export function removeProfile(id: string): void {
  const p = profileById(id)
  if (!p) return
  leaveProfile(id)
  if (daemons.current === id) daemons.current = ''
  if (daemons.previous === id) daemons.previous = ''
  if (daemons.failure?.id === id) daemons.failure = null
  forgetCredential(id)
  renamePrefix(storageKey('daemon', p.url) + ':', '')
  daemons.profiles = daemons.profiles.filter((q) => q.id !== id)
  save()
}

function leaveProfile(id: string) {
  if (daemons.current === id) return disconnectDaemon()
  if (chatId() !== id) return
  // Removing a guest chat must not forget the user's selected workspace.
  cancelChatSwitch()
  pinned.value = null
  disconnect()
  void switchFromUI(daemons.current)
}

// ---- light live feeds for visited or explicitly followed daemons ----

let restoreOnReady = false

function forgetHost(id: string) {
  activeHosts.get(id)?.stop?.()
  activeHosts.delete(id)
}

function clearHosts() {
  restoreOnReady = false
  cancelChatSwitch()
  pinned.value = null
  for (const id of activeHosts.keys()) forgetHost(id)
}

function observe(id: string, startup = false) {
  const feed = activeHosts.get(id)
  if (!feed || (!startup && !feed.list) || feed.stop) return
  const url = feed.url
  const credential = credentialOf(id)
  let timer: ReturnType<typeof setTimeout>
  let client: ReturnType<typeof newClient> | undefined
  let delay = 500
  const stop = () => {
    clearTimeout(timer)
    if (pinned.value?.url === url) pinned.value.call = undefined
    feed.stop = undefined
    feed.working = feed.waiting = 0
    client?.close()
  }
  feed.stop = stop

  const dial = async () => {
    const profile = profileById(id)
    if (feed.stop !== stop || profile?.url !== url) return
    if (!credential || credentialOf(id) !== credential || (startup && !canFollowAtStartup(profile))) return forgetHost(id)
    const c = newClient(url, credential, { callTimeout: 8000 })
    client = c
    const current = () => feed.stop === stop && client === c
    const sidebar = pinned.value?.url === url ? pinned.value : null
    const browsing = () => current() && authenticated && pinned.value === sidebar
    let authenticated = false
    let pushed = false
    // This host's latest info. Plugin sidebar updates that arrive while the
    // initial live list is in flight must survive its publication below.
    let known: DaemonInfo | undefined
    let published = false
    const lookup = (logicalIds: string[]) => c.call(Methods.SessionsList, { indexed: true, logicalIds })
    const owns = (list: ParkedList) => current() && authenticated && c.state === 'open' &&
      activeHosts.get(id) === feed && feed.list === list
    const accept = (sessions: SessionInfo[]) => {
      if (browsing() && sidebar) {
        sidebar.live = sessions
        sidebar.loaded = true
      }
      const list = feed.list
      if (list) updateParked(list, sessions, lookup, () => owns(list))
      Object.assign(feed, liveCounts(sessions.filter(s => !s.hidden)))
    }
    c.on(Events.SessionsLive, data => {
      if (!current() || !authenticated || c.state !== 'open') return
      pushed = true
      accept(data.sessions ?? [])
    })
    c.on(Events.SessionsChanged, () => {
      if (browsing() && sidebar) sidebar.historyVersion++
      const list = feed.list
      if (list && owns(list)) void refreshParkedTitles(list, lookup, () => owns(list))
    })
    c.on(Events.ProjectsChanged, data => {
      if (browsing() && sidebar) sidebar.projects = data.projects ?? []
    })
    c.on(Events.PluginSidebarChanged, data => {
      if (!current() || !authenticated || c.state !== 'open' || !known) return
      // A full replacement; a new object so readers of sidebar.info update.
      known = { ...known }
      patchDaemonPluginInfo(known, Events.PluginSidebarChanged, data)
      if (published && browsing() && sidebar) sidebar.info = known
    })
    c.onState(state => {
      if (state !== 'reconnecting' || !current()) return
      if (browsing() && sidebar) sidebar.call = undefined
      clearTimeout(timer)
      feed.working = feed.waiting = 0
      feed.status = 'offline'
      // Redial as a fresh client so a revoked credential is classified,
      // rather than retried indefinitely as a dropped connection.
      client = undefined
      queueMicrotask(() => c.close()) // after the client's reconnect timer is installed
      timer = setTimeout(dial, delay)
    })
    timer = setTimeout(() => c.close(), 10000)
    try {
      const info = await c.connect()
      if (!current() || c.state !== 'open') return
      clearTimeout(timer)
      const carried = feed.list
      if (carried) checkInstance(carried, info)
      else feed.list = shallowReactive<ParkedList>({ info, cache: new ActiveCache(url), projects: [], rows: [], viewed: '', dismissed: new Map() })
      known = info
      authenticated = true
      const snapshot = await c.call(Methods.SessionsLive)
      if (!current() || c.state !== 'open') return
      if (!pushed) accept(snapshot.sessions ?? [])
      // A title may have finished between connections. Recheck only carried
      // startup cards that are still idle after merging the live snapshot.
      if (carried && owns(carried)) void refreshParkedTitles(carried, lookup, () => owns(carried))
      if (browsing() && sidebar) {
        sidebar.info = known
        published = true
        sidebar.skew = info.now ? info.now - Date.now() : 0
        sidebar.call = c.call.bind(c)
        sidebar.historyVersion++
      }
      feed.status = 'online'
      delay = 500
    } catch (e) {
      if (!current()) return
      // Once the handshake succeeded, a slow or failed initial live list
      // is a sync failure, not evidence of a rejected pairing.
      feed.working = feed.waiting = 0
      clearTimeout(timer)
      const timedOut = c.state === 'closed'
      c.close()
      const status = authenticated ? 'offline' : await classify(url, e, timedOut)
      if (!current()) return
      client = undefined
      feed.status = status
      if (retryable(status)) {
        delay = Math.min(delay * 2, 8000)
        timer = setTimeout(dial, delay)
      }
    }
  }
  feed.status = 'checking'
  void dial()
}

// ---- checking a daemon ----

export function liveCounts(list: readonly SessionInfo[] = daemon.live): { working: number; waiting: number } {
  let working = 0
  let waiting = 0
  for (const s of list) {
    if (s.status === Statuses.Waiting) waiting++
    else if (s.status === Statuses.Working || s.phase === Phases.Starting) working++
  }
  return { working, waiting }
}

/**
 * classify explains a failed connection: the address is not secure, this
 * browser is not paired, the protocol differs, the daemon refused the
 * credential (close 4401), the daemon answers HTTP but no encrypted
 * connection was established (for example an older mogud or page), or
 * nothing answers. A reachable daemon alone never means a bad credential.
 */
export async function classify(url: string, err: unknown, timedOut = false): Promise<DaemonStatus> {
  if (!isAllowedDaemonURL(url)) return 'insecure'
  if (err instanceof MoguError && err.code === LocalCodes.NotPaired) return 'needs-pairing'
  if (err instanceof MoguError && err.code === LocalCodes.Insecure) return 'insecure'
  if (err instanceof MoguError && err.code === LocalCodes.Incompatible) return 'incompatible'
  if (err instanceof MoguError && err.local && err.code === LocalCodes.Unauthorized) return 'rejected'
  if (timedOut) return 'offline'
  return (await reachable(healthURL(url))) ? 'handshake-failed' : 'offline'
}

/**
 * checkDaemon opens a separate short connection: daemon.info (the protocol
 * is checked), then sessions.live; it is always closed again. It never
 * touches the live connection or any store.
 */
export async function checkDaemon(url: string, credential: string, timeoutMs = 3000, opts: { live?: boolean; signal?: AbortSignal } = {}): Promise<DaemonCheck> {
  if (!isAllowedDaemonURL(url)) return { status: 'insecure', working: 0, waiting: 0 }
  if (!isDeviceCredential(credential)) return { status: 'needs-pairing', working: 0, waiting: 0 }
  if (opts.signal?.aborted) return { status: 'checking', working: 0, waiting: 0 }
  const c = newClient(url, credential, { callTimeout: timeoutMs })
  let timedOut = false
  const timer = setTimeout(() => {
    timedOut = true
    c.close()
  }, timeoutMs)
  const stop = () => c.close()
  opts.signal?.addEventListener('abort', stop)
  let authenticated = false
  try {
    const info = await c.connect()
    authenticated = true
    if (opts.live === false) return { status: 'online', working: 0, waiting: 0, info }
    const live = await c.call(Methods.SessionsLive, {}, { timeout: timeoutMs })
    return { status: 'online', ...liveCounts(live?.sessions ?? []), info }
  } catch (e) {
    if (opts.signal?.aborted) return { status: 'checking', working: 0, waiting: 0 }
    return { status: authenticated ? 'offline' : await classify(url, e, timedOut), working: 0, waiting: 0 }
  } finally {
    clearTimeout(timer)
    opts.signal?.removeEventListener('abort', stop)
    c.close()
  }
}

const daemonLabels: Record<DaemonStatus, [string, string]> = {
  checking: ['Checking…', '检测中…'],
  online: ['Online', '在线'],
  offline: ['Offline', '离线'],
  rejected: ['Credential not accepted', '凭据未被接受'],
  'handshake-failed': ['Encrypted connection failed', '加密连接未建立'],
  incompatible: ['Incompatible', '协议不兼容'],
  'needs-pairing': ['Not paired', '未配对'],
  insecure: ['Needs wss://', '需要 wss://'],
}

export function workspaceState() {
  if (!pinned.value) return connection.state
  const status = activeHosts.get(daemons.current)?.status
  return status === 'online' ? 'open' : status ?? 'offline'
}

export function connectionLabel(fallback = t('Disconnected', '已断开')) {
  if (pinned.value) return statusText(activeHosts.get(daemons.current)?.status ?? 'offline')
  if (connection.state === 'open') return t('Connected', '已连接')
  if (connection.state === 'connecting') return t('Connecting…', '正在连接…')
  if (connection.state === 'reconnecting') return t('Reconnecting…', '正在重连…')
  return fallback
}

export function statusDot(s: ClientState | DaemonStatus, inactive = 'bg-danger') {
  if (s === 'open' || s === 'online') return 'bg-success'
  if (s === 'checking' || s === 'connecting' || s === 'reconnecting') return 'bg-warning animate-pulse-soft'
  if (s === 'needs-pairing') return 'bg-dim'
  return s === 'idle' || s === 'closed' ? inactive : 'bg-danger'
}

export function statusText(s: DaemonStatus): string {
  return t(...daemonLabels[s])
}

/** statusHelp explains a failure in a sentence. */
export function statusHelp(s: DaemonStatus, p?: DaemonProfile): string {
  switch (s) {
    case 'offline':
      return t('Cannot reach the daemon. Check that mogud is running and the address is right.', '连不上 daemon。请确认 mogud 正在运行且地址正确。')
    case 'rejected':
      return t(
        'The daemon did not accept this browser\'s device credential (it may have been revoked or belong to another daemon). The saved pairing is kept; if this persists, pair again.',
        'daemon 未接受此浏览器的设备凭据（可能已被撤销或属于其他 daemon）。已保存的配对不会被删除；若持续出现，请重新配对。',
      )
    case 'handshake-failed':
      return t(
        'The daemon is reachable, but no encrypted connection was established. If mogud or Mogu Web was just updated, reload this page; both must support the same encrypted protocol. The saved pairing is kept.',
        'daemon 可以访问，但加密连接未建立。如果刚更新过 mogud 或 Mogu Web，请刷新页面，两者需支持相同的加密协议。已保存的配对不受影响。',
      )
    case 'incompatible':
      return t('This daemon speaks another protocol version. Update Mogu Web or mogud.', '此 daemon 的协议版本不同，请更新 Mogu Web 或 mogud。')
    case 'needs-pairing':
      return p?.legacy
        ? t(
            'Tokens are no longer accepted. Run mogud --pair on the daemon host and pair this browser.',
            '已不再接受 token。请在 daemon 主机上运行 mogud --pair，为此浏览器重新配对。',
          )
        : t('Run mogud --pair on the daemon host, then pair this browser with its PIN.', '请在 daemon 主机上运行 mogud --pair，再用显示的 PIN 为此浏览器配对。')
    case 'insecure':
      return insecureHelp(p?.url ?? '')
    default:
      return ''
  }
}

/**
 * insecureHelp explains why an address is not used: an https:// page needs
 * wss:// for another computer (mixed content); otherwise the address is not
 * a plain ws:// or wss:// address (no user info, query or fragment).
 */
export function insecureHelp(url: string): string {
  if (url && isBlockedByPage(url)) {
    return t(
      'An https:// page needs wss://. Use wss://, or open Mogu Web over http://.',
      'https 页面需要 wss://。请改用 wss://，或改用 http:// 打开 Mogu Web。',
    )
  }
  return t(
    'Enter a ws:// or wss:// address without user name, query or fragment, e.g. ws://192.168.1.10:8765/ws.',
    '请输入不带用户名、查询参数或片段的 ws:// 或 wss:// 地址，例如 ws://192.168.1.10:8765/ws。',
  )
}

// ---- switching ----

/** openDaemonPanel shows the switcher (revealing the sidebar that holds it). */
export function openDaemonPanel(): void {
  revealSidebar()
  daemons.panel = true
}

/** requestPairing asks the switcher to show the pairing form (of a profile, or a new daemon for ''). */
export function requestPairing(id = ''): void {
  daemons.pairRequest = { id, n: daemons.pairRequest.n + 1 }
}

let switchSequence = 0
let pendingChat: ReturnType<typeof newClient> | undefined

export function cancelChatSwitch() {
  pendingChat?.close()
  pendingChat = undefined
}

function leaveForegroundUI(opts: { panel?: boolean; drawer?: boolean } = {}): void {
  closeAllLayers()
  closeInspector()
  if (opts.panel) daemons.panel = false
  if (opts.drawer) ui.drawerOpen = false
}

// Authenticate first. A failed/offline destination must not tear down either
// the current chat or the workspace that owns Projects and Recents.
async function focusChat(id: string, url: string, credential: string, target?: ParkedRow) {
  const feed = activeHosts.get(id)
  const previous = chatId()
  const old = activeHosts.get(previous)
  if (!feed?.list || !old || !daemon.info) return
  const list = feed.list
  const c = pendingChat = newClient(url, credential)
  const timeout = setTimeout(() => c.close(), 10000)
  try {
    const info = await c.connect()
    if (pendingChat !== c || c.state !== 'open' || feed !== activeHosts.get(id) ||
        profileById(id)?.url !== url || credentialOf(id) !== credential ||
        previous !== chatId() || old !== activeHosts.get(previous) || !daemon.info) {
      c.close()
      return
    }
    checkInstance(list, info)
    if (target) {
      const key = workKey(target)
      if (!list.rows.some(row => workKey(row) === key)) {
        c.close()
        toast('warning', t('Session no longer available', '会话已不可用'))
        return
      }
      list.viewed = key
    }
    pendingChat = undefined
    feed.stop?.()
    old.list = parkActive(daemon.info)
    if (!pinned.value) pinWorkspace(connection.url, hasWorkspaceDraft.value)
    leaveForegroundUI({ panel: true, drawer: !!target })
    attachClient(url, c, info)
    if (id === daemons.current) {
      // Keep the selected project through the return handshake. The
      // authoritative projects.list response will reconcile any edits.
      daemon.projects = pinned.value!.projects

      daemon.projectsLoaded = pinned.value!.projectsLoaded
      pinned.value = null
    }
    observe(previous)
    return connection.generation
  } catch (e) {
    c.close()
    if (pendingChat === c) toast('warning', t('Cannot open session: ', '无法打开会话：') + errorMessage(e))
    throw e
  } finally {
    clearTimeout(timeout)
    if (pendingChat === c) pendingChat = undefined
  }
}

// The workspace owns navigation, new drafts and management actions. Restore
// its RPC channel *before* any such command can consult chat-local handles.
export function inWorkspace(action: () => void) {
  cancelChatSwitch()
  if (!pinned.value) return action()
  const id = daemons.current
  const url = pinned.value.url
  const credential = credentialOf(id)
  if (!credential || profileById(id)?.url !== url) return requestPairing(id)
  void focusChat(id, url, credential).then(gen => {
    if (gen === connection.generation && id === daemons.current && !pinned.value &&
        connection.state === 'open' && connection.url === url) action()
  }).catch(() => {})
}

/**
 * switchTo connects to a saved daemon. The current one's views and drafts are
 * saved, every daemon store is reset and the other daemon's own state comes
 * back. Calls still waiting for a reply end as "outcome unknown" and are
 * never sent again; runs on the old daemon go on there. It rejects when the
 * daemon cannot be reached (daemons.failure says why). A profile this
 * browser is not paired with is not connected: the pairing form is requested.
 */
export async function switchTo(id: string, target?: ParkedRow, freshPairing = false): Promise<void> {
  const p = profileById(id)
  if (!p) return
  const feed = activeHosts.get(id)
  if (target && !feed?.list?.rows.includes(target)) return
  const credential = credentialOf(id)
  if (!credential || !isAllowedDaemonURL(p.url)) {
    requestPairing(id)
    return
  }
  cancelChatSwitch()
  if (target || (pinned.value && id === daemons.current && feed?.list)) {
    await focusChat(id, p.url, credential, target)
    return
  }
  if (pinned.value && chatId() === id && connection.state === 'open') {
    pinned.value = null
    daemons.previous = daemons.current
    daemons.current = id
    daemons.panel = false
    setCwd('')
    if (daemon.projectsLoaded) reconcileWorkspace()
    p.lastUsed = Date.now()
    if (!freshPairing) {
      save(id)
      return
    }
  }
  const live = connection.state === 'open' || connection.state === 'reconnecting' || connection.state === 'connecting'
  // Pairing again must authenticate with the newly issued credential.
  if (!freshPairing && daemons.current === id && live && connection.url === p.url) {
    daemons.panel = false
    return
  }
  const previous = chatId()
  const workspaceId = daemons.current
  pinned.value = null
  const seq = ++switchSequence
  const url = p.url
  feed?.stop?.()
  if (previous && previous !== id) {
    daemons.previous = workspaceId
    // Do not overwrite a parked list when leaving a failed connection.
    const old = activeHosts.get(previous)
    if (old && old.url === connection.url && daemon.info) old.list = parkActive(daemon.info)
  }
  leaveForegroundUI({ panel: true, drawer: true })
  daemons.current = id
  daemons.failure = null
  daemons.switching = id
  const current = () => seq === switchSequence && daemons.current === id && p.url === url
  try {
    if (previous !== id) observe(previous)
    await connect({ url, credential })
  } catch (e) {
    if (current()) {
      const status = await classify(url, e)
      if (current()) {
        if (feed && activeHosts.get(id) === feed) {
          if (retryable(status)) feed.status = status
          else forgetHost(id)
        }
        daemons.failure = { id, status, message: errorMessage(e) }
      }
    }
    throw e
  } finally {
    if (seq === switchSequence) daemons.switching = ''
  }
}

// The connect screen explains daemons.failure after a user-initiated switch.
export const switchFromUI = (id: string, freshPairing = false) => switchTo(id, undefined, freshPairing).catch(() => {})

/** Disconnect the workspace and all observers; the profile stays current. */
export function disconnectDaemon(forget = false): void {
  switchSequence++
  daemons.switching = ''
  clearHosts()
  leaveForegroundUI()
  disconnect()
  if (forget && daemons.current) forgetCredential(daemons.current)
}

// ---- wiring ----

const installReadyHook = once(() => {
  // Remember explicit workspace choices, never a guest chat's endpoint.
  onReady((info) => {
    const p = profileByURL(connection.url)
    if (!p || pinned.value) return
    daemons.current = p.id
    p.lastUsed = Date.now()
    p.hostname = info.hostname
    p.version = info.version
    save(p.id)
  })
})

/** The page owns Active and its background sockets. Loading or editing the
 * saved profile list alone must not opt a caller into background traffic. */
export const installDaemonsStore = once(() => {
  if (typeof document === 'undefined') return
  onReady(() => {
    const p = profileByURL(connection.url)
    if (!p) return
    if (!activeHosts.has(p.id)) {
      activeHosts.set(p.id, shallowReactive({ url: p.url, status: 'online', working: 0, waiting: 0 }))
    }
    // Once per page, never on foreground reconnects or guest chat switches.
    if (!restoreOnReady || pinned.value) return
    restoreOnReady = false
    for (const other of daemons.profiles) {
      if (!other.followAtStartup || activeHosts.has(other.id) || !canFollowAtStartup(other)) continue
      activeHosts.set(other.id, shallowReactive({ url: other.url, status: 'checking', working: 0, waiting: 0 }))
      observe(other.id, true)
    }
  })
  // Header, sidebar, delete and lost-session events all leave the same
  // empty guest view. A failed handshake leaves it disabled; New retries.
  watch(() => !!pinned.value && !activeTab.value && connection.state === 'open', empty => {
    if (empty) inWorkspace(showHome)
  })
  window.addEventListener('pagehide', e => { if (!e.persisted) clearHosts() })
  watch(
    () => {
      const p = currentProfile()
      return p && connection.state !== 'idle' ? profileLabel(p) : ''
    },
    (label) => {
      document.title = label ? label + ' · Mogu' : 'Mogu'
    },
    { immediate: true },
  )
})
