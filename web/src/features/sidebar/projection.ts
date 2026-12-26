import { trimDir } from '@/lib/format'
import type { RowState } from './history'

// Reserve the empty key for No project, including when / itself is saved.
export function projectDir(path: string) {
  return path && (trimDir(path) || '/')
}

interface Source {
  cwd?: string
  projectCwd: string
  logicalId?: string
  file?: string
  session?: string
  state: RowState
  liveIndex?: number
}
interface ViewSource extends Source {
  key: string
  hostId: string
  current?: boolean
  unread?: boolean
  lastViewed?: boolean
}
interface HistorySource extends Source {
  tabId?: string
  saved?: boolean
}

/** Count idle history in place, including viewed sessions. Keep work and unpublished rows visible. */
export function previewRows<R extends { active?: ViewSource; recent?: HistorySource }>(rows: R[], limit: number) {
  if (limit >= rows.length) return { visible: rows, more: false }
  let idle = 0
  const visible = rows.filter(({ active, recent }) => {
    if (!recent || recent.saved === false || (active ?? recent).state) return true
    return idle++ < limit || active?.current || active?.unread
  })
  return { visible, more: visible.length < rows.length }
}

/** History determines the position of a session; opening it only adds state and actions. */
export function projectSessions<A extends ViewSource, H extends HistorySource>(
  views: A[], history: H[], workspaceHost: string, limit: number,
  registered: (host: string, dir: string) => boolean,
) {
  type Row = { active?: A; recent?: H }
  type Group = { key: string; host: string; cwd: string; rows: Row[] }
  const byHost = new Map<string, Row[]>()
  const index = new Map<string, Row>()
  for (const a of views) {
    const row = { active: a }
    if (!byHost.has(a.hostId)) byHost.set(a.hostId, [])
    // Match any view onto its history, but a retained idle subscription is
    // not by itself a reason to add a row outside the loaded pages.
    if (a.state || a.current || a.unread || a.lastViewed || (a.session && !a.file && !a.logicalId)) {
      byHost.get(a.hostId)!.push(row)
    }
    if (a.hostId !== workspaceHost) continue
    index.set('tab:' + a.key, row)
    if (a.logicalId) index.set('id:' + a.logicalId, row)
    if (a.file) index.set('file:' + a.file, row)
    if (a.session) index.set('session:' + a.session, row)
  }

  const listed: Row[] = []
  for (const h of history) {
    const match = [h.tabId && 'tab:' + h.tabId, h.logicalId && 'id:' + h.logicalId,
      h.file && 'file:' + h.file, h.session && 'session:' + h.session]
      .map(key => key ? index.get(key) : undefined)
      .find(row => row && (!h.logicalId || !row.active?.logicalId || h.logicalId === row.active.logicalId))
    if (match?.recent) continue
    const row = match ?? {}
    row.recent = h
    listed.push(row)
  }

  // Keep hosts in first-use order. Work not yet published stays visible;
  // idle tabs beyond the loaded pages follow the history, not the reverse.
  const extra = byHost.get(workspaceHost)?.filter(row => !row.recent) ?? []
  byHost.set(workspaceHost, [
    ...extra.filter(row => row.active?.state),
    ...listed,
    ...extra.filter(row => !row.active?.state),
  ])
  // In progress follows the live feed within each host, not visit order.
  const hosts = [...byHost.values()]
  const order = (row: Row) => row.recent?.liveIndex ?? row.active?.liveIndex ?? -1
  const working = hosts.flatMap(rows => rows.filter(row => (row.active ?? row.recent)?.state)
    .sort((a, b) => order(a) - order(b)))
  const idle: Row[] = []
  const groups = new Map<string, Group>()
  const { visible, more } = previewRows(hosts.flat(), limit)
  for (const row of visible) {
    const source = row.active ?? row.recent!
    if (!source.state) idle.push(row)

    const host = row.active?.hostId ?? workspaceHost
    // A restored tab may know only its checkout while the indexed summary
    // still records a different owning project.
    const owner = row.recent?.projectCwd && row.recent.projectCwd !== row.recent.cwd ? row.recent : source
    const dir = projectDir(owner.projectCwd)
    const cwd = registered(host, dir) ? dir : ''
    const key = host + '\0' + cwd
    let group = groups.get(key)
    if (!group) {
      group = { key, host, cwd, rows: [] }
      groups.set(key, group)
    }
    group.rows.push(row)
  }
  return { working, idle, projects: [...groups.values()], more }
}
