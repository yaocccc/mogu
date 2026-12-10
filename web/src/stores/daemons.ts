import { reactive, watch } from 'vue'
import { reachable } from '@/protocol/client'
import { LocalCodes, MoguError, errorMessage } from '@/protocol/errors'
import { Methods, Phases, Statuses } from '@/protocol/types'
import type { DaemonInfo, SessionInfo } from '@/protocol/types'
import { readJSON, removeKey, renamePrefix, storageKey, writeJSON } from '@/lib/storage'
import { autoName, healthURL, isBlockedByPage, portOf } from '@/lib/daemonurl'
import { t } from '@/lib/i18n'
import { narrow } from '@/lib/media'
import { connect, connection, disconnect, newClient, normalizeURL } from './connection'
import { daemon } from './daemon'
import { closeAllLayers, closeInspector, setSidebarHidden, ui } from './ui'

/**
 * The daemons this page knows. One is connected at a time; switching
 * disconnects the current one (its state is saved and reset by the other
 * stores) and connects the other, whose own viewed session, drafts and project come
 * back from the preferences kept per daemon address (stores/prefs.ts).
 *
 * Storage (localStorage unless noted):
 *   mogu.web.v1:daemons            { v: 1, current, profiles: DaemonProfile[] } — never a token
 *   mogu.web.v1:daemon-token:<id>  the token, only when the profile says "remember"
 *   sessionStorage, same key        the token for this browser tab (always)
 *   mogu.web.v1:daemon:<url>:…     per-daemon preferences (views and drafts, project)
 */

export interface DaemonProfile {
  id: string
  /** Normalized WebSocket URL, without a token. Unique in the list. */
  url: string
  /** The user's name for it; '' = automatic (autoName). */
  name: string
  /** Keep the token in localStorage (else this browser tab only). */
  remember: boolean
  /** Last known daemon.info host name and version. */
  hostname: string
  version: string
  /** Last switch to it (ms). */
  lastUsed: number
}

/**
 * What is known about a daemon that is not the live connection (a probe),
 * or why the live connection failed.
 */
export type DaemonStatus = 'checking' | 'online' | 'offline' | 'rejected' | 'incompatible' | 'needs-token' | 'blocked'

export interface DaemonCheck {
  status: DaemonStatus
  /** Running sessions that are working (or starting) / waiting for an answer. */
  working: number
  waiting: number
  info?: DaemonInfo
}

export const daemons = reactive({
  profiles: [] as DaemonProfile[],
  /** The profile connected (or being connected) to; '' for none. */
  current: '',
  /** The profile before the last switch, for "back". */
  previous: '',
  /** A switch in progress (profile id). */
  switching: '',
  /** Why the last switch failed (shown by the connect screen). */
  failure: null as { id: string; status: DaemonStatus; message: string } | null,
  /** The switcher panel is open. */
  panel: false,
  /** Bumped to ask the panel to show a profile's token form. */
  tokenRequest: { id: '', n: 0 },
})

const LIST_KEY = storageKey('daemons')
const tokenKey = (id: string) => storageKey('daemon-token', id)
/** The single target of earlier versions (migrated into the list). */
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

function clean(v: unknown): DaemonProfile | null {
  if (!v || typeof v !== 'object') return null
  const o = v as Record<string, unknown>
  if (typeof o.id !== 'string' || !o.id || typeof o.url !== 'string') return null
  let url: string
  try {
    url = normalizeURL(o.url)
  } catch {
    return null
  }
  const str = (x: unknown) => (typeof x === 'string' ? x : '')
  return {
    id: o.id,
    url,
    name: str(o.name).trim(),
    remember: o.remember === true,
    hostname: str(o.hostname),
    version: str(o.version),
    lastUsed: typeof o.lastUsed === 'number' && Number.isFinite(o.lastUsed) ? o.lastUsed : 0,
  }
}

function save(): void {
  writeJSON(LIST_KEY, { v: 1, current: daemons.current, profiles: daemons.profiles })
}

// ---- tokens ----

/** tokenOf is the profile's token: this tab's, else the remembered one. */
export function tokenOf(id: string): string {
  const s = readJSON<unknown>(tokenKey(id), '', 'session')
  if (typeof s === 'string' && s) return s
  const l = readJSON<unknown>(tokenKey(id), '')
  return typeof l === 'string' ? l : ''
}

export function hasToken(id: string): boolean {
  return !!tokenOf(id)
}

function storeToken(id: string, token: string, remember: boolean): void {
  if (!token) return
  writeJSON(tokenKey(id), token, 'session')
  if (remember) writeJSON(tokenKey(id), token)
  else removeKey(tokenKey(id))
}

/** forgetToken drops the profile's token from both storages. */
export function forgetToken(id: string): void {
  removeKey(tokenKey(id))
  removeKey(tokenKey(id), 'session')
  const p = profileById(id)
  if (p && p.remember) {
    p.remember = false
    save()
  }
}

// ---- the list ----

export function profileById(id: string): DaemonProfile | undefined {
  return daemons.profiles.find((p) => p.id === id)
}

export function profileByURL(url: string): DaemonProfile | undefined {
  let u: string
  try {
    u = normalizeURL(url)
  } catch {
    return undefined
  }
  return daemons.profiles.find((p) => p.url === u)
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
 * loadDaemons reads the list. The single connection kept by earlier
 * versions becomes the first profile, with its token where it was.
 */
export function loadDaemons(): void {
  const raw = readJSON<unknown>(LIST_KEY, null)
  const list = raw && typeof raw === 'object' && Array.isArray((raw as { profiles?: unknown }).profiles) ? ((raw as { profiles: unknown[] }).profiles.map(clean).filter(Boolean) as DaemonProfile[]) : null
  const seen = new Set<string>()
  daemons.profiles = (list ?? []).filter((p) => (seen.has(p.url) ? false : (seen.add(p.url), true)))
  const cur = raw && typeof raw === 'object' ? (raw as { current?: unknown }).current : ''
  daemons.current = typeof cur === 'string' && profileById(cur) ? cur : ''

  const oldURL = readJSON<unknown>(OLD_TARGET, '')
  const oldLocal = readJSON<unknown>(OLD_TOKEN, '')
  const oldSession = readJSON<unknown>(OLD_TOKEN, '', 'session')
  if (!list && typeof oldURL === 'string' && oldURL) {
    let url = ''
    try {
      url = normalizeURL(oldURL)
    } catch {
      /* not a daemon address: nothing to migrate */
    }
    if (url) {
      const p: DaemonProfile = { id: newId(), url, name: '', remember: typeof oldLocal === 'string' && !!oldLocal, hostname: '', version: '', lastUsed: Date.now() }
      daemons.profiles = [p]
      daemons.current = p.id
      const token = (typeof oldSession === 'string' && oldSession) || (typeof oldLocal === 'string' && oldLocal) || ''
      storeToken(p.id, token, p.remember)
    }
    save()
  }
  // Another browser tab of the old version kept its token in this tab's
  // sessionStorage: give it to the matching profile.
  if (typeof oldSession === 'string' && oldSession && typeof oldURL === 'string' && oldURL) {
    const p = profileByURL(oldURL)
    if (p && !readJSON<unknown>(tokenKey(p.id), '', 'session')) writeJSON(tokenKey(p.id), oldSession, 'session')
  }
  removeKey(OLD_TOKEN)
  removeKey(OLD_TOKEN, 'session')
}

export interface ProfileInput {
  url: string
  name?: string
  token?: string
  remember?: boolean
}

/** addProfile saves a new daemon; it fails when the address is already saved. */
export function addProfile(input: ProfileInput): DaemonProfile {
  const url = normalizeURL(input.url)
  if (profileByURL(url)) throw new Error('duplicate')
  const p: DaemonProfile = { id: newId(), url, name: (input.name ?? '').trim(), remember: !!input.remember, hostname: '', version: '', lastUsed: 0 }
  daemons.profiles.push(p)
  if (input.token) storeToken(p.id, input.token, p.remember)
  save()
  return p
}

/**
 * updateProfile changes a saved daemon. A new address moves its saved drafts
 * and project with it; an empty token keeps the saved one.
 */
export function updateProfile(id: string, input: ProfileInput): DaemonProfile {
  const p = profileById(id)
  if (!p) throw new Error('unknown daemon')
  const url = normalizeURL(input.url)
  const other = profileByURL(url)
  if (other && other.id !== id) throw new Error('duplicate')
  if (url !== p.url) {
    renamePrefix(storageKey('daemon', p.url) + ':', storageKey('daemon', url) + ':')
    p.url = url
    p.hostname = ''
    p.version = ''
  }
  if (input.name !== undefined) p.name = input.name.trim()
  if (input.remember !== undefined) p.remember = input.remember
  const token = input.token || tokenOf(id)
  if (token) storeToken(id, token, p.remember)
  save()
  return p
}

/** removeProfile forgets a daemon, its token and the drafts saved for it here. */
export function removeProfile(id: string): void {
  const p = profileById(id)
  if (!p) return
  if (daemons.current === id) {
    if (connection.state !== 'idle') disconnect()
    daemons.current = ''
  }
  if (daemons.previous === id) daemons.previous = ''
  if (daemons.failure?.id === id) daemons.failure = null
  forgetToken(id)
  renamePrefix(storageKey('daemon', p.url) + ':', '')
  daemons.profiles = daemons.profiles.filter((q) => q.id !== id)
  save()
}

/**
 * importTarget takes #url=…&token=… from the address: the profile with
 * that address gets the token (a new one is added). Without a URL the
 * token goes to the current profile. Returns the profile id, or ''.
 */
export function importTarget(target: { url?: string; token?: string }): string {
  let p = target.url ? profileByURL(target.url) : currentProfile()
  if (!p && target.url) {
    try {
      p = addProfile({ url: target.url })
    } catch {
      return ''
    }
  }
  if (!p) return ''
  if (target.token) storeToken(p.id, target.token, p.remember)
  daemons.current = p.id
  save()
  return p.id
}

// ---- checking a daemon ----

function counts(list: readonly SessionInfo[]): { working: number; waiting: number } {
  let working = 0
  let waiting = 0
  for (const s of list) {
    if (s.status === Statuses.Waiting) waiting++
    else if (s.status === Statuses.Working || s.phase === Phases.Starting) working++
  }
  return { working, waiting }
}

/** liveCounts counts the connected daemon's running sessions. */
export function liveCounts(): { working: number; waiting: number } {
  return counts(daemon.live)
}

/**
 * classify explains a failed connection: the page blocks it, the protocol
 * differs, the daemon answers HTTP but refused the WebSocket (a wrong
 * token, most likely), or nothing answers.
 */
export async function classify(url: string, err: unknown, timedOut = false): Promise<DaemonStatus> {
  if (isBlockedByPage(url)) return 'blocked'
  if (err instanceof MoguError && err.code === LocalCodes.Incompatible) return 'incompatible'
  if (timedOut) return 'offline'
  return (await reachable(healthURL(url))) ? 'rejected' : 'offline'
}

/**
 * checkDaemon opens a separate short connection: daemon.info (the protocol
 * is checked), then sessions.live; it is always closed again. It never
 * touches the live connection or any store.
 */
export async function checkDaemon(url: string, token: string, timeoutMs = 3000, opts: { live?: boolean; signal?: AbortSignal } = {}): Promise<DaemonCheck> {
  if (isBlockedByPage(url)) return { status: 'blocked', working: 0, waiting: 0 }
  if (!token) return { status: 'needs-token', working: 0, waiting: 0 }
  if (opts.signal?.aborted) return { status: 'checking', working: 0, waiting: 0 }
  const c = newClient(url, token, { callTimeout: timeoutMs })
  let timedOut = false
  const timer = setTimeout(() => {
    timedOut = true
    c.close()
  }, timeoutMs)
  const stop = () => c.close()
  opts.signal?.addEventListener('abort', stop)
  try {
    const info = await c.connect()
    if (opts.live === false) return { status: 'online', working: 0, waiting: 0, info }
    const live = await c.call(Methods.SessionsLive, {}, { timeout: timeoutMs })
    return { status: 'online', ...counts(live?.sessions ?? []), info }
  } catch (e) {
    if (opts.signal?.aborted) return { status: 'checking', working: 0, waiting: 0 }
    return { status: await classify(url, e, timedOut), working: 0, waiting: 0 }
  } finally {
    clearTimeout(timer)
    opts.signal?.removeEventListener('abort', stop)
    c.close()
  }
}

/** statusText names a status for people. */
export function statusText(s: DaemonStatus): string {
  switch (s) {
    case 'checking':
      return t('Checking…', '检测中…')
    case 'online':
      return t('Online', '在线')
    case 'offline':
      return t('Offline', '离线')
    case 'rejected':
      return t('Token rejected', 'token 无效')
    case 'incompatible':
      return t('Incompatible', '协议不兼容')
    case 'needs-token':
      return t('Needs a token', '需要 token')
    case 'blocked':
      return t('Blocked by the browser', '被浏览器拦截')
  }
}

/** statusHelp explains a failure in a sentence. */
export function statusHelp(s: DaemonStatus): string {
  switch (s) {
    case 'offline':
      return t('Cannot reach the daemon. Check that mogud is running and the address is right.', '连不上 daemon。请确认 mogud 正在运行且地址正确。')
    case 'rejected':
      return t(
        'The daemon is reachable but refused the connection: check the token (and the path of the address).',
        'daemon 可以访问，但拒绝了连接：请检查 token（以及地址的路径）。',
      )
    case 'incompatible':
      return t('This daemon speaks another protocol version. Update Mogu Web or mogud.', '此 daemon 的协议版本不同，请更新 Mogu Web 或 mogud。')
    case 'needs-token':
      return t('This browser has no token for this daemon. Enter it to connect.', '此浏览器没有该 daemon 的 token，请输入后连接。')
    case 'blocked':
      return t(
        'An https page cannot open ws:// to another computer. Use wss:// (TLS) or an SSH tunnel to localhost.',
        'https 页面不能用 ws:// 连接其他电脑。请使用 wss://（TLS）或通过 SSH 隧道连到 localhost。',
      )
    default:
      return ''
  }
}

// ---- switching ----

/** openDaemonPanel shows the switcher (revealing the sidebar that holds it). */
export function openDaemonPanel(): void {
  if (narrow.value) ui.drawerOpen = true
  else if (ui.sidebarHidden) setSidebarHidden(false)
  daemons.panel = true
}

export function closeDaemonPanel(): void {
  daemons.panel = false
}

/** requestToken asks the switcher to show the token form of a profile. */
export function requestToken(id: string): void {
  daemons.tokenRequest = { id, n: daemons.tokenRequest.n + 1 }
}

/**
 * switchTo connects to a saved daemon. The current one's views and drafts are
 * saved, every daemon store is reset and the other daemon's own state comes
 * back. Calls still waiting for a reply end as "outcome unknown" and are
 * never sent again; runs on the old daemon go on there. It rejects when the
 * daemon cannot be reached (daemons.failure says why). A profile without a
 * token is not connected: the token form is requested instead.
 */
export async function switchTo(id: string, opts: { token?: string; remember?: boolean } = {}): Promise<void> {
  const p = profileById(id)
  if (!p) return
  if (opts.remember !== undefined && opts.remember !== p.remember) {
    p.remember = opts.remember
    save()
  }
  if (opts.token) storeToken(id, opts.token, p.remember)
  const token = tokenOf(id)
  if (!token) {
    requestToken(id)
    return
  }
  const live = connection.state === 'open' || connection.state === 'reconnecting' || connection.state === 'connecting'
  if (daemons.current === id && live && connection.url === p.url && !opts.token) {
    daemons.panel = false
    return
  }
  if (daemons.current && daemons.current !== id) daemons.previous = daemons.current
  closeAllLayers()
  closeInspector()
  ui.drawerOpen = false
  daemons.panel = false
  daemons.current = id
  daemons.failure = null
  daemons.switching = id
  p.lastUsed = Date.now()
  save()
  try {
    const info = await connect({ url: p.url, token })
    p.hostname = info.hostname
    p.version = info.version
    save()
  } catch (e) {
    if (daemons.current === id) daemons.failure = { id, status: await classify(p.url, e), message: errorMessage(e) }
    throw e
  } finally {
    if (daemons.switching === id) daemons.switching = ''
  }
}

/** disconnectDaemon closes the live connection; the profile stays current. */
export function disconnectDaemon(forget = false): void {
  closeAllLayers()
  closeInspector()
  disconnect()
  if (forget && daemons.current) forgetToken(daemons.current)
}

// ---- wiring ----

let installed = false

/** installDaemonsStore keeps the page title on the current daemon (once). */
export function installDaemonsStore(): void {
  if (installed) return
  installed = true
  if (typeof document === 'undefined') return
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
}
