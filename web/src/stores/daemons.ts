import { reactive, watch } from 'vue'
import { once } from '@/lib/once'
import { finite, obj, str } from '@/lib/values'
import { reachable, type ClientState } from '@/protocol/client'
import { LocalCodes, MoguError, errorMessage } from '@/protocol/errors'
import { Methods, Phases, Statuses, type DaemonInfo, type SessionInfo } from '@/protocol/types'
import { readJSON, removeKey, renamePrefix, storageKey, writeJSON } from '@/lib/storage'
import { autoName, healthURL, isBlockedByPage, portOf } from '@/lib/daemonurl'
import { isAllowedDaemonURL, isDeviceCredential } from '@/protocol/auth'
import { t } from '@/lib/i18n'
import { connect, connection, disconnect, newClient, normalizeURL, onReady, tryNormalizeURL } from './connection'
import { daemon } from './daemon'
import { closeAllLayers, closeInspector, revealSidebar, ui } from './ui'

/**
 * The daemons this page knows. One is connected at a time; switching
 * disconnects the current one (its state is saved and reset by the other
 * stores) and connects the other, whose own viewed session, drafts and project come
 * back from the preferences kept per daemon address (stores/prefs.ts).
 *
 * A daemon is usable only after pairing (protocol/auth.ts, lib/pairing.ts):
 * the daemon host opens a pairing window, this page presents its PIN and
 * the host approves the check code both show. The page then holds its own
 * device credential; it never holds the daemon's master token.
 *
 * Storage (localStorage unless noted):
 *   mogu.web.v1:daemons                 { v: 1, current, profiles: DaemonProfile[] } — never a secret
 *   mogu.web.v1:daemon-credential:<id>  the device credential, only when the profile says "remember"
 *   sessionStorage, same key             the device credential for this browser tab (always)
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
  /** Keep the device credential in localStorage (else this browser tab only). */
  remember: boolean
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
export type DaemonStatus = 'checking' | 'online' | 'offline' | 'rejected' | 'incompatible' | 'needs-pairing' | 'insecure'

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

function clean(v: unknown): DaemonProfile | null {
  const o = obj(v)
  if (!o || typeof o.id !== 'string' || !o.id || typeof o.url !== 'string') return null
  const url = tryNormalizeURL(o.url)
  if (!url) return null
  return {
    id: o.id,
    url,
    name: str(o.name).trim(),
    remember: o.remember === true,
    hostname: str(o.hostname),
    version: str(o.version),
    lastUsed: finite(o.lastUsed) ?? 0,
    deviceId: str(o.deviceId),
    legacy: o.legacy === true,
  }
}

// On disk `current` is the last verified target, not this tab's pending selection.
function save(verified?: string, invalidated?: string): void {
  const previous = readJSON<{ current?: string } | null>(LIST_KEY, null)?.current
  const current = verified ?? (previous && previous !== invalidated && profileById(previous) ? previous : '')
  writeJSON(LIST_KEY, { v: 1, current, profiles: daemons.profiles })
}

// ---- device credentials ----

/** credentialOf is the profile's device credential: this tab's, else the remembered one. */
export function credentialOf(id: string): string {
  const s = readJSON<unknown>(credentialKey(id), '', 'session')
  if (isDeviceCredential(s)) return s
  const l = readJSON<unknown>(credentialKey(id), '')
  return isDeviceCredential(l) ? l : ''
}

/** isPaired: this browser holds a device credential for the profile. */
export function isPaired(id: string): boolean {
  return !!credentialOf(id)
}

function storeCredential(id: string, credential: string, remember: boolean): void {
  if (!isDeviceCredential(credential)) return
  writeJSON(credentialKey(id), credential, 'session')
  if (remember) writeJSON(credentialKey(id), credential)
  else removeKey(credentialKey(id))
}

/** forgetCredential drops the profile's device credential from both storages. */
export function forgetCredential(id: string): void {
  removeKey(credentialKey(id))
  removeKey(credentialKey(id), 'session')
  const p = profileById(id)
  if (p && (p.remember || p.deviceId)) {
    p.remember = false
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
      const p: DaemonProfile = { id: newId(), url, name: '', remember: false, hostname: '', version: '', lastUsed: Date.now(), deviceId: '', legacy: true }
      daemons.profiles = [p]
      daemons.current = p.id
    }
    changed = true
  }
  for (const p of daemons.profiles) {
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
  const p: DaemonProfile = { id: newId(), url, name: (input.name ?? '').trim(), remember: false, hostname: '', version: '', lastUsed: 0, deviceId: '', legacy: false }
  daemons.profiles.push(p)
  save()
  return p
}

/**
 * updateProfile renames a saved daemon or changes its address. A new
 * address moves its saved drafts and project with it, and drops the device
 * credential: it belongs to the daemon at the old address.
 */
export function updateProfile(id: string, input: ProfileInput): DaemonProfile {
  const p = profileById(id)
  if (!p) throw new Error('unknown daemon')
  const url = normalizeURL(input.url)
  const other = profileByURL(url)
  if (other && other.id !== id) throw new Error('duplicate')
  const moved = url !== p.url
  if (moved) {
    renamePrefix(storageKey('daemon', p.url) + ':', storageKey('daemon', url) + ':')
    if (daemons.current === id && connection.state !== 'idle') disconnect()
    forgetCredential(id)
    p.url = url
    p.hostname = ''
    p.version = ''
  }
  if (input.name !== undefined) p.name = input.name.trim()
  save(undefined, moved ? id : undefined)
  return p
}

export interface PairedInput {
  url: string
  credential: string
  deviceId: string
  remember: boolean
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
  p.remember = input.remember
  p.deviceId = input.deviceId
  p.legacy = false
  storeCredential(p.id, input.credential, p.remember)
  if (daemons.failure?.id === p.id) daemons.failure = null
  save()
  return p
}

/** removeProfile forgets a daemon, its credential and the drafts saved for it here. */
export function removeProfile(id: string): void {
  const p = profileById(id)
  if (!p) return
  if (daemons.current === id) {
    if (connection.state !== 'idle') disconnect()
    daemons.current = ''
  }
  if (daemons.previous === id) daemons.previous = ''
  if (daemons.failure?.id === id) daemons.failure = null
  forgetCredential(id)
  renamePrefix(storageKey('daemon', p.url) + ':', '')
  daemons.profiles = daemons.profiles.filter((q) => q.id !== id)
  save()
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
 * classify explains a failed connection: the address is not secure, this
 * browser is not paired, the protocol differs, the daemon answers HTTP but
 * refused the WebSocket (the credential was revoked or belongs to another
 * daemon, most likely), or nothing answers.
 */
export async function classify(url: string, err: unknown, timedOut = false): Promise<DaemonStatus> {
  if (!isAllowedDaemonURL(url)) return 'insecure'
  if (err instanceof MoguError && err.code === LocalCodes.NotPaired) return 'needs-pairing'
  if (err instanceof MoguError && err.code === LocalCodes.Insecure) return 'insecure'
  if (err instanceof MoguError && err.code === LocalCodes.Incompatible) return 'incompatible'
  if (timedOut) return 'offline'
  return (await reachable(healthURL(url))) ? 'rejected' : 'offline'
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

const daemonLabels: Record<DaemonStatus, [string, string]> = {
  checking: ['Checking…', '检测中…'],
  online: ['Online', '在线'],
  offline: ['Offline', '离线'],
  rejected: ['Pairing no longer valid', '配对已失效'],
  incompatible: ['Incompatible', '协议不兼容'],
  'needs-pairing': ['Not paired', '未配对'],
  insecure: ['Needs wss://', '需要 wss://'],
}

export function connectionLabel(fallback = t('Disconnected', '已断开')) {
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
        'The daemon is reachable but refused this browser: its pairing was revoked or is for another daemon. Pair again.',
        'daemon 可以访问，但拒绝了此浏览器：配对已被撤销或属于其他 daemon。请重新配对。',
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

export function closeDaemonPanel(): void {
  daemons.panel = false
}

/** requestPairing asks the switcher to show the pairing form (of a profile, or a new daemon for ''). */
export function requestPairing(id = ''): void {
  daemons.pairRequest = { id, n: daemons.pairRequest.n + 1 }
}

/**
 * switchTo connects to a saved daemon. The current one's views and drafts are
 * saved, every daemon store is reset and the other daemon's own state comes
 * back. Calls still waiting for a reply end as "outcome unknown" and are
 * never sent again; runs on the old daemon go on there. It rejects when the
 * daemon cannot be reached (daemons.failure says why). A profile this
 * browser is not paired with is not connected: the pairing form is requested.
 */
export async function switchTo(id: string): Promise<void> {
  const p = profileById(id)
  if (!p) return
  const credential = credentialOf(id)
  if (!credential || !isAllowedDaemonURL(p.url)) {
    requestPairing(id)
    return
  }
  const live = connection.state === 'open' || connection.state === 'reconnecting' || connection.state === 'connecting'
  if (daemons.current === id && live && connection.url === p.url) {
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
  try {
    await connect({ url: p.url, credential })
  } catch (e) {
    if (daemons.current === id) daemons.failure = { id, status: await classify(p.url, e), message: errorMessage(e) }
    throw e
  } finally {
    if (daemons.switching === id) daemons.switching = ''
  }
}

// The connect screen explains daemons.failure after a user-initiated switch.
export const switchFromUI = (id: string) => switchTo(id).catch(() => {})

/** disconnectDaemon closes the live connection; the profile stays current. */
export function disconnectDaemon(forget = false): void {
  closeAllLayers()
  closeInspector()
  disconnect()
  if (forget && daemons.current) forgetCredential(daemons.current)
}

// ---- wiring ----

const installReadyHook = once(() => {
  // Only the live client emits this hook, after daemon.info, including reconnects.
  onReady((info) => {
    const p = profileByURL(connection.url)
    if (!p) return
    daemons.current = p.id
    p.lastUsed = Date.now()
    p.hostname = info.hostname
    p.version = info.version
    save(p.id)
  })
})

/** installDaemonsStore keeps the page title on the current daemon (once). */
export const installDaemonsStore = once(() => {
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
})
