import { shallowReactive } from 'vue'
import { knownSummaryTitle } from '@/lib/format'
import { Phases, Statuses, type DaemonInfo, type ProjectRef, type SessionInfo, type SessionsListResult } from '@/protocol/types'
import { ownerBackendOf, sameDaemonInstance } from './daemon'
import { identity } from './routes'
import type { DaemonStatus } from './daemons'

/** Background updates change sidebar summaries only, never foreground tabs. */
export interface ParkedRow {
  at?: number
  live?: SessionInfo
  delegatedBy?: string
  child?: SessionInfo
  logicalId?: string
  source?: string
  session: string
  file: string
  cwd: string
  projectCwd?: string
  title: string
  titlePending?: boolean
  status?: SessionInfo['status']
  unread: boolean
}

export interface ParkedList {
  info: DaemonInfo
  projects: ProjectRef[]
  rows: ParkedRow[]
  viewed: string
}

interface ActiveHost {
  url: string
  list?: ParkedList // absent for the foreground, whose tabs are authoritative
  status: DaemonStatus
  working: number
  waiting: number
  stop?: () => void
  loadProjects?: () => void
}

// Page-only, in first successful connection order, regardless of focus.
export const activeHosts = shallowReactive(new Map<string, ActiveHost>())
export const workKey = (s: { logicalId?: string; file?: string; session: string }) => identity(s) || 'handle:' + s.session
export function workStatus(s?: { status?: SessionInfo['status']; phase?: string } | null) {
  return s?.phase === Phases.Starting && s.status !== Statuses.Waiting ? Statuses.Working : s?.status
}
export const isLiveWork = (s?: { status?: SessionInfo['status']; phase?: string } | null) =>
  workStatus(s) === Statuses.Working || s?.status === Statuses.Waiting

// Archived sessions stay out of activity lists, but must not lose a prompt.
export const waitingSubtask = (s: SessionInfo) => !!s.delegatedBy && s.status === Statuses.Waiting

/** One live signal per parent, never a substitute for the parent's own status. */
export function childWork(live: readonly SessionInfo[]) {
  const work = new Map<string, SessionInfo>()
  for (const s of live) {
    if (!s.delegatedBy || !isLiveWork(s) || (s.hidden && !waitingSubtask(s))) continue
    const current = work.get(s.delegatedBy)
    if (!current || (s.status === Statuses.Waiting && current.status !== Statuses.Waiting)) work.set(s.delegatedBy, s)
  }
  return work
}

export function liveTitle(s?: SessionInfo | null): string {
  return [s?.name, s?.title].find(text => text && text !== 'New session' && text !== s?.logicalId && text !== s?.nativeId && text !== s?.session) || ''
}

// Discovery and handle updates can arrive in either order. A run start
// alone is not evidence of a new message.
export function activity(s?: { modified?: number } | null, known = 0) {
  return Math.max(known, s?.modified || 0)
}

export function checkInstance(list: ParkedList, info: DaemonInfo) {
  if (sameDaemonInstance(info, list.info)) {
    if (info.backends) list.info = { ...list.info, backends: info.backends }
    return
  }
  // Never resolve an old handle against a restarted daemon.
  list.info = info
  list.rows = list.rows.filter(identity).map(row => ({ ...row, session: '', status: undefined, live: undefined, child: undefined }))
  if (list.viewed.startsWith('handle:')) list.viewed = ''
}

type TitleLookup = (logicalIds: string[]) => Promise<SessionsListResult>

// Return matching requested rows plus whether the reply is complete and scoped;
// only a complete reply may prune missing parked rows.
export async function lookupSummaries(query: TitleLookup, ids: string[]) {
  if (!ids.length) return
  let result: SessionsListResult
  try { result = await query(ids) } catch { return }
  if (!Array.isArray(result?.sessions)) return
  const requested = new Set(ids)
  const found = new Map<string, SessionsListResult['sessions'][number]>()
  let scoped = true
  for (const s of result.sessions) {
    if (!s?.logicalId || !requested.has(s.logicalId)) scoped = false
    else if (!found.has(s.logicalId)) found.set(s.logicalId, s)
  }
  const complete = scoped && !result.next && (result.total == null || result.total <= result.sessions.length)
  return { found, complete, titlesPending: result.titlesPending }
}

/** Resolve titles for parked views without opening a conversation on an observer. */
export async function refreshParkedTitles(list: ParkedList, query: TitleLookup, currentHost: () => boolean) {
  const ids = list.rows.flatMap(r => r.titlePending && r.logicalId ? [r.logicalId] : [])
  for (let i = 0; i < ids.length && currentHost(); i += 200) {
    const result = await lookupSummaries(query, ids.slice(i, i + 200))
    if (!currentHost()) return
    if (!result) continue
    list.rows = list.rows.map(row => {
      if (!row.titlePending || !row.logicalId || row.title || isLiveWork(row)) return row
      const summary = result.found.get(row.logicalId)
      if (!summary) return row
      const title = knownSummaryTitle(summary)
      return { ...row, cwd: summary.cwd, file: summary.file, source: summary.source || row.source, projectCwd: summary.projectCwd || row.projectCwd,
        at: activity(summary, row.at), title, titlePending: !title && (!result.complete || result.titlesPending) }
    })
  }
}

/** Follow the host's live order. Only the last selection and unread completions
 * need to survive when a saved session leaves the feed. */
export function updateParked(list: ParkedList, live: SessionInfo[]) {
  const work = childWork(live)
  const previous = new Map(list.rows.map(row => [workKey(row), row]))
  const rows: ParkedRow[] = []
  const current = new Map(live.map(s => [workKey(s), s]))
  for (const [key, s] of current) {
    // The first turn can promote a provisional handle to a logical ID.
    const handle = 'handle:' + s.session
    const row = previous.get(key) ?? previous.get(handle)
    if (list.viewed === handle) list.viewed = key
    previous.delete(handle)
    previous.delete(key)
    const child = work.get(s.logicalId || '')
    // A hidden parent has no row of its own. Keep its pending action
    // for the off-page path below, but do not advertise routine work.
    if (s.logicalId && (!s.hidden || child?.status !== Statuses.Waiting)) work.delete(s.logicalId)
    if (s.hidden && !waitingSubtask(s)) continue
    // Keep only actionable child targets (or the selected child) for switching.
    if (s.delegatedBy && s.status !== Statuses.Waiting && key !== list.viewed) continue
    const working = isLiveWork(s)
    const unread = !s.delegatedBy && (!!row?.unread || (isLiveWork(row) && !working))
    if (!working && !unread && !child && key !== list.viewed) continue
    const title = liveTitle(s) || row?.title || ''
    rows.push({
      logicalId: s.logicalId, delegatedBy: s.delegatedBy, child, file: s.file || row?.file || '',
      source: ownerBackendOf(s) || row?.source || undefined,
      session: s.session, cwd: s.cwd || row?.cwd || '', projectCwd: s.projectCwd || row?.projectCwd,
      title, status: workStatus(s), at: activity(s, row?.at),
      titlePending: working ? undefined : !title && !!s.logicalId && (row?.titlePending ?? true),
      live: !identity(s) || working ? s : undefined, unread,
    })
  }
  // A parent need not have a live handle. Reuse its metadata across pushes.
  let needsTitles = false
  for (const [logicalId, child] of work) {
    const key = identity({ logicalId })
    const row = previous.get(key)
    previous.delete(key)
    rows.push({
      logicalId, session: '', cwd: row?.cwd || '', file: row?.file || '', projectCwd: row?.projectCwd,
      title: row?.title || '', source: row?.source, at: row?.at, child,
      unread: !!row?.unread || isLiveWork(row), titlePending: !row?.title && (row?.titlePending ?? true),
    })
    if (!row?.title && !row?.child) needsTitles = true
  }
  for (const [key, row] of previous) {
    if (!identity(row)) continue
    const unread = !row.delegatedBy && (row.unread || isLiveWork(row))
    if (!unread && key !== list.viewed) continue
    rows.push({ ...row, session: '', status: undefined, live: undefined, child: undefined, unread,
      titlePending: !row.title && (row.titlePending ?? true) })
  }
  list.rows = rows
  if (list.viewed && !rows.some(row => workKey(row) === list.viewed)) list.viewed = ''
  return needsTitles
}
