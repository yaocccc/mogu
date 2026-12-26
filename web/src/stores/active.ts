import { shallowReactive } from 'vue'
import { knownSummaryTitle } from '@/lib/format'
import { registerTestReset } from '@/lib/testReset'
import { activity, lookupActive, type ActiveCache, type ActiveLookup } from './activeCache'
import { Phases, Statuses, type DaemonInfo, type ProjectRef, type SessionInfo } from '@/protocol/types'
import { ownerBackendOf, sameDaemonInstance } from './daemon'
import { identity } from './routes'
import type { DaemonStatus } from './daemons'

/** Background updates change sidebar summaries only, never foreground tabs. */
export interface ParkedRow {
  at?: number
  live?: SessionInfo
  logicalId?: string
  source?: string
  session: string
  file: string
  cwd: string
  title: string
  titlePending?: boolean
  status?: SessionInfo['status']
  unread: boolean
}

export interface ParkedList {
  cache: ActiveCache
  info: DaemonInfo
  projects: ProjectRef[]
  rows: ParkedRow[]
  viewed: string
  dismissed: Map<string, SessionInfo['status']>
}

interface ActiveHost {
  url: string
  list?: ParkedList // absent for the foreground, whose tabs are authoritative
  status: DaemonStatus
  working: number
  waiting: number
  stop?: () => void
}

// Page-only, in first successful connection order, regardless of focus.
export const activeHosts = shallowReactive(new Map<string, ActiveHost>())
registerTestReset(() => {
  for (const host of activeHosts.values()) host.stop?.()
  activeHosts.clear()
}, 'teardown')
export const workKey = (s: { logicalId?: string; file?: string; session: string }) => identity(s) || 'handle:' + s.session
export function workStatus(s?: { status?: SessionInfo['status']; phase?: string } | null) {
  return s?.phase === Phases.Starting && s.status !== Statuses.Waiting ? Statuses.Working : s?.status
}
export const isLiveWork = (s?: { status?: SessionInfo['status']; phase?: string } | null) =>
  workStatus(s) === Statuses.Working || s?.status === Statuses.Waiting

export function liveTitle(s?: SessionInfo | null): string {
  return [s?.name, s?.title].find(text => text && text !== 'New session' && text !== s?.logicalId && text !== s?.nativeId && text !== s?.session) || ''
}

export function closeParked(list: ParkedList, row: ParkedRow) {
  if (!list.rows.includes(row)) return
  const key = workKey(row)
  if (list.viewed === key) list.viewed = ''
  if (isLiveWork(row)) list.dismissed.set(key, row.status!)
  list.rows = list.rows.filter(item => item !== row)
  list.cache.sync(list.rows.filter(r => !list.dismissed.has(workKey(r))))
}

export function checkInstance(list: ParkedList, info: DaemonInfo) {
  if (sameDaemonInstance(info, list.info)) {
    if (info.backends) list.info = { ...list.info, backends: info.backends }
    return
  }
  // Never resolve an old handle against a restarted daemon.
  list.info = info
  list.rows = list.rows.filter(identity).map(row => ({ ...row, session: '', status: undefined, live: undefined }))
  list.dismissed.clear()
  if (list.viewed.startsWith('handle:')) list.viewed = ''
}

// Suppress repeated updates, not a new request for input. A live handle
// can acquire a durable identity between closing and the next update.
export function pruneDismissed(dismissed: ParkedList['dismissed'], live: SessionInfo[]) {
  if (!dismissed.size) return
  const next = new Map<string, SessionInfo['status']>()
  for (const s of live) {
    const key = workKey(s)
    const last = dismissed.get(key) ?? dismissed.get('handle:' + s.session)
    if (last && isLiveWork(s)) next.set(key, s.status === Statuses.Waiting ? last : Statuses.Working)
  }
  dismissed.clear()
  for (const [key, status] of next) dismissed.set(key, status)
}

// Show a new question as a summary, without resubscribing a closed tab.
// Closing the question itself suppresses it until the next working phase.
export function showWork(s: SessionInfo, dismissed: ParkedList['dismissed']) {
  const last = dismissed.get(workKey(s))
  return isLiveWork(s) && (!last || (s.status === Statuses.Waiting && last === Statuses.Working))
}

/** Only cold startup rows retain this flag across unrelated live snapshots. */
export async function refreshParkedTitles(list: ParkedList, query: ActiveLookup, currentHost: () => boolean) {
  const ids = list.rows.flatMap(r => r.titlePending && r.logicalId ? [r.logicalId] : [])
  const result = await lookupActive(query, ids)
  if (!result || !currentHost()) return
  list.rows = list.rows.map(row => {
    if (!row.titlePending || !row.logicalId || row.title || row.session) return row
    const summary = result.found.get(row.logicalId)
    const title = summary ? knownSummaryTitle(summary) : ''
    return { ...row, source: summary?.source || row.source, title, titlePending: !title && (!result.complete || result.titlesPending) }
  })
}

/** Follow new work just as in the foreground. Keep saved sessions in place
 * after completion, even if the daemon has released their temporary handle. */
export function updateParked(list: ParkedList, live: SessionInfo[], query: ActiveLookup, currentHost: () => boolean) {
  const current = new Map(live.map(s => [workKey(s), s]))
  // A brand-new handle may gain a file or logical ID during its first turn.
  // Only match by handle if the old row had no durable identity yet.
  const saved = new Map(live.filter(identity).map(s => ['handle:' + s.session, workKey(s)]))
  const existing = new Set(list.rows.map(workKey))
  const reminders = new Set(list.dismissed.keys())
  pruneDismissed(list.dismissed, live)
  const rows: ParkedRow[] = []
  function append(s?: SessionInfo, row?: ParkedRow) {
    if (s?.hidden || (!s && (!row || !identity(row)))) return
    rows.push({
      logicalId: s?.logicalId || row?.logicalId, file: s?.file || row?.file || '',
      source: ownerBackendOf(s) || row?.source || undefined,
      session: s?.session || '', cwd: s?.cwd || row?.cwd || '',
      title: liveTitle(s) || row?.title || '', status: workStatus(s),
      titlePending: !s && row?.titlePending,
      at: activity(s) || row?.at || list.cache.time(s?.logicalId),
      live: s && !identity(s) ? s : undefined,
      unread: !!row?.unread || (isLiveWork(row) && !isLiveWork(s)),
    })
  }
  for (const row of list.rows) {
    const old = workKey(row)
    const key = saved.get(old) ?? old
    if (old === list.viewed) list.viewed = key
    if (old !== key && existing.has(key)) continue
    const s = current.get(key)
    if (!reminders.has(old) || (s && showWork(s, list.dismissed))) append(s, row)
    current.delete(key)
  }
  const kept = rows.length
  for (const s of current.values()) if (showWork(s, list.dismissed)) append(s)
  list.rows = [...rows.slice(kept), ...rows.slice(0, kept)]
  const cache = list.cache
  cache.sync(list.rows.filter(r => !list.dismissed.has(workKey(r))), live.flatMap(s => s.hidden && s.logicalId ? [s.logicalId] : []))
  if (cache.started) return
  cache.started = true
  list.rows.sort((a, b) => (b.at || 0) - (a.at || 0))

  const initial = new Map(list.rows.map(r => [workKey(r), r.at || 0]))
  void cache.restore(query, currentHost).then(saved => {
    if (!currentHost() || !saved.length) return
    for (const r of saved) initial.set(workKey(r), r.at || 0)
    list.rows = [...list.rows, ...saved].sort((a, b) =>
      (initial.get(workKey(b)) ?? Infinity) - (initial.get(workKey(a)) ?? Infinity))
  })
}
