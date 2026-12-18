import { shallowReactive } from 'vue'
import { Statuses, type DaemonInfo, type ProjectRef, type SessionInfo } from '@/protocol/types'
import { identity } from './routes'
import type { DaemonStatus } from './daemons'

/** Background updates change sidebar summaries only, never foreground tabs. */
export interface ParkedRow {
  logicalId?: string
  session: string
  file: string
  cwd: string
  title: string
  status?: SessionInfo['status']
  unread: boolean
}

export interface ParkedList {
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
export const workKey = (s: { logicalId?: string; file?: string; session: string }) => identity(s) || 'handle:' + s.session
export const isLiveWork = (s?: { status?: SessionInfo['status'] } | null) => s?.status === Statuses.Working || s?.status === Statuses.Waiting

export function liveTitle(s?: SessionInfo | null): string {
  return [s?.name, s?.title].find(text => text && text !== 'New session' && text !== s?.logicalId && text !== s?.nativeId && text !== s?.session) || ''
}

export function closeParked(list: ParkedList, row: ParkedRow) {
  if (!list.rows.includes(row)) return
  const key = workKey(row)
  if (list.viewed === key) list.viewed = ''
  if (isLiveWork(row)) list.dismissed.set(key, row.status!)
  list.rows = list.rows.filter(item => item !== row)
}

export function checkInstance(list: ParkedList, info: DaemonInfo) {
  if (info.startedAt && info.startedAt === list.info.startedAt && info.pid === list.info.pid) return
  // Never resolve an old handle against a restarted daemon.
  list.info = info
  list.rows = list.rows.filter(identity).map(row => ({ ...row, session: '', status: undefined }))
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
    if (last && isLiveWork(s)) next.set(key, s.status === Statuses.Waiting ? last : s.status)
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

/** Follow new work just as in the foreground. Keep saved sessions in place
 * after completion, even if the daemon has released their temporary handle. */
export function updateParked(list: ParkedList, live: SessionInfo[]) {
  const current = new Map(live.map(s => [workKey(s), s]))
  // A brand-new handle may gain a file or logical ID during its first turn.
  // Only match by handle if the old row had no durable identity yet.
  const saved = new Map(live.filter(identity).map(s => ['handle:' + s.session, workKey(s)]))
  pruneDismissed(list.dismissed, live)
  const rows: ParkedRow[] = []
  function append(s?: SessionInfo, row?: ParkedRow) {
    if (s?.hidden || (!s && (!row || !identity(row)))) return
    rows.push({
      logicalId: s?.logicalId || row?.logicalId, file: s?.file || row?.file || '',
      session: s?.session || '', cwd: s?.cwd || row?.cwd || '',
      title: liveTitle(s) || row?.title || '', status: s?.status,
      unread: !!row?.unread || (isLiveWork(row) && !isLiveWork(s)),
    })
  }
  for (const row of list.rows) {
    const old = workKey(row)
    const key = saved.get(old) ?? old
    if (old === list.viewed) list.viewed = key
    append(current.get(key), row)
    current.delete(key)
  }
  for (const s of current.values()) if (showWork(s, list.dismissed)) append(s)
  list.rows = rows
}
