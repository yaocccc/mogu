import { readJSON, writeJSON } from '@/lib/storage'
import { knownSummaryTitle } from '@/lib/format'
import type { SessionsListResult } from '@/protocol/types'
import { prefKey } from './prefs'
import type { ParkedRow } from './active'

// One logicalIds request (at most 200 IDs) covers the whole bucket.
const LIMIT = 200
type Entry = { logicalId: string; at: number }
type Member = { logicalId?: string; at?: number }
export type ActiveLookup = (logicalIds: string[]) => Promise<SessionsListResult>

// Return matching requested rows plus whether the reply is complete and scoped;
// only a complete reply may prune missing startup or parked rows.
export async function lookupActive(query: ActiveLookup, ids: string[]) {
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

function read(key: string) {
  const rows = readJSON<Entry[]>(key, [])
  const times = new Map<string, number>()
  if (Array.isArray(rows)) for (const row of rows.slice(0, LIMIT)) {
    if (typeof row?.logicalId === 'string' && row.logicalId && Number.isFinite(row.at)) times.set(row.logicalId, row.at)
  }
  return times
}

export function activity(s?: { modified?: number; workingStartedAt?: number } | null) {
  return s?.modified || s?.workingStartedAt || 0
}

/** Page-local membership travels with the host when it moves between
 * foreground and observation. Never save a page's entire (possibly stale)
 * list over another page's edits, even when refreshing activity times. */
export class ActiveCache {
  private key: string
  private members = new Set<string>()
  // This page may itself push previously cached rows out of the 200 most
  // recent. That is not a close on another page or a limit on displayed rows.
  private displaced = new Set<string>()
  private initial: Map<string, number>
  started = false

  constructor(url: string) {
    this.key = prefKey('active', 'daemon', url)
    this.initial = read(this.key)
  }

  time(id?: string) {
    return id && this.initial.get(id) || 0
  }

  forget(id: string) {
    this.members.delete(id)
    this.displaced.delete(id)
    const times = read(this.key)
    if (times.delete(id)) this.save(times)
  }

  sync(rows: Member[], remove: string[] = []) {
    const next = new Map<string, number>()
    for (const row of rows) if (row.logicalId) next.set(row.logicalId, row.at || 0)
    if (!remove.length && next.size === this.members.size && [...next.keys()].every(id => this.members.has(id))) return
    const times = read(this.key)
    for (const id of this.members) if (!next.has(id)) {
      times.delete(id)
      this.displaced.delete(id)
    }
    for (const id of remove) {
      times.delete(id)
      this.displaced.delete(id)
    }
    for (const [id, at] of next) {
      if (this.members.has(id) && !times.has(id) && !this.displaced.has(id)) continue
      times.set(id, at || times.get(id) || Date.now())
    }
    this.members = new Set(next.keys())
    this.save(times)
  }

  private save(times: Map<string, number>) {
    const rows = Array.from(times, ([logicalId, at]) => ({ logicalId, at }))
    rows.sort((a, b) => b.at - a.at)
    for (const [index, row] of rows.entries()) {
      if (index >= LIMIT) this.displaced.add(row.logicalId)
      else this.displaced.delete(row.logicalId)
    }
    writeJSON(this.key, rows.slice(0, LIMIT))
  }

  // Called once, after the first valid live snapshot. The caller sorts
  // that cohort only; additions during the RPC stay above the cohort.
  async restore(query: ActiveLookup, current: () => boolean, viewed?: string) {
    const ids = [...this.initial.keys()]
    const result = await lookupActive(query, ids)
    if (!result || !result.complete || !current()) return []
    const { found } = result
    const times = read(this.key)
    const rows: ParkedRow[] = []
    for (const logicalId of ids) {
      if (!times.has(logicalId) && !this.displaced.has(logicalId)) continue
      // Live work is authoritative even before its first history entry.
      // The independently reopened, idle chat can still use its list time.
      if (this.members.has(logicalId) && (logicalId !== viewed || !found.has(logicalId))) continue
      const s = found.get(logicalId)
      if (!s) {
        if (times.get(logicalId) === this.initial.get(logicalId)) times.delete(logicalId)
        continue
      }
      const at = activity(s) || times.get(logicalId) || this.time(logicalId)
      const title = knownSummaryTitle(s)
      rows.push({
        logicalId, at, source: s.source || undefined, file: s.file || '', cwd: s.cwd || '', title, session: '', unread: false,
        titlePending: !title && result.titlesPending,
      })
      times.set(logicalId, at)
      this.members.add(logicalId)
    }
    this.save(times)
    return rows
  }
}
