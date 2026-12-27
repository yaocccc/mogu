import { computed } from 'vue'
import { hostPort } from '@/lib/daemonurl'
import { baseName, oneLine, trimDir, truncate } from '@/lib/format'
import { t } from '@/lib/i18n'
import { Methods, type InboxItem, type InboxMarkParams, type ProjectRef } from '@/protocol/types'
import { activeHosts, workStatus, type ParkedList } from '@/stores/active'
import { call, connection, isOpen } from '@/stores/connection'
import { backendIdentityOf, daemon, inbox, initialLive, ownerBackendOf, sameDaemonInstance } from '@/stores/daemon'
import { cancelChatSwitch, chatId, openInboxChat, profileById, profileLabel } from '@/stores/daemons'
import { isBusy, isDraft, openSession, sessions, tabLive, tabProjectCwd, tabTime, tabTitle } from '@/stores/sessions'
import { projectName } from '@/stores/workspace'
import { resolveBrandMark } from '@/ui/brandMarks'
import { deletionPending } from '../sidebar/actions'
import { stateOf } from '../sidebar/history'

export interface Task extends Omit<InboxItem, 'kind'> {
  kind: 'waiting' | 'error' | 'unread' | 'working'
  key: string
  hostId: string
  host: string
  offline: boolean
  project: string
  projectLabel: string
  backend: string
  logo: string
  open: () => void | (() => void)
}

const priority = { waiting: 0, error: 1, unread: 2, working: 3 }

export const hosts = computed(() => {
  const front = chatId()
  const ids = new Set(activeHosts.keys())
  if (daemon.info) ids.add(front)
  return Array.from(ids, id => {
    const feed = activeHosts.get(id)
    const profile = profileById(id)
    const url = id === front ? connection.url : feed?.url
    const name = profile ? profileLabel(profile) : id === front ? daemon.info?.hostname : ''
    const offline = id === front ? !isOpen() || !initialLive.value : feed?.status !== 'online' || !feed.list
    return { id, label: oneLine(name) || hostPort(url || '') || t('Local host', '本机'), offline }
  })
})

function location(root: string, cwd: string, projects?: ProjectRef[]) {
  const project = projectName(root, projects)
  const tree = cwd && trimDir(cwd) !== trimDir(root) ? oneLine(baseName(cwd)) : ''
  return { projectLabel: project, project: tree ? project + '/' + tree : project }
}

// Without an optional daemon projection we know only the status and local
// unread flag. An arbitrary transcript tail cannot identify this turn's reply.
// Isolate fallback invalidation per tab. A streaming delta replaces the
// snapshot but should not rebuild the board or walk every other tab.
const localRows = computed(() => sessions.tabs.map(tab =>
  computed<InboxItem | undefined>(previous => {
    const meta = tab.snapshot?.meta
    const live = tab.summary ?? tabLive(tab)
    if (isDraft(tab) || tab.importingFile || meta?.hidden || live?.hidden) return
    const dialog = meta?.dialogs?.[0]
    const form = dialog?.questionnaire
    const state = workStatus(meta ?? live)
    const kind = stateOf(state, meta?.dialogs?.length) || (isBusy(tab) || tab.sending ? 'working'
      : state === 'error' && tab.unread ? 'error' : tab.unread ? 'unread' : '')
    if (!kind) return
    const row: InboxItem = {
      logicalId: tab.logicalId, session: tab.session || live?.session, kind, title: tabTitle(tab),
      backendId: ownerBackendOf(meta ?? live) || tab.source,
      at: dialog?.created || live?.workingStartedAt || tabTime(tab),
      cwd: meta?.cwd || tab.cwd, projectCwd: tabProjectCwd(tab),
      summary: kind === 'waiting' ? form?.questions[form.active]?.question || dialog?.title || dialog?.message || form?.message
        : kind === 'error' ? meta?.error || live?.error : undefined,
    }
    if (previous && Object.keys(row).every(k => row[k as keyof InboxItem] === previous[k as keyof InboxItem])) return previous
    return row
  }),
))

function parkedRows(list: ParkedList, offline: boolean): InboxItem[] {
  const rows: InboxItem[] = []
  for (const item of list.rows) {
    if (item.live?.hidden) continue
    const kind = (!offline && stateOf(item.status)) || (item.unread ? 'unread' : '')
    if (!kind) continue
    rows.push({
      logicalId: item.logicalId, session: item.session, kind, title: item.title || baseName(item.file),
      cwd: item.cwd, projectCwd: item.projectCwd, at: item.at || 0, backendId: item.source,
    })
  }
  return rows
}

export const tasks = computed<Task[]>(() => {
  const rows = new Map<string, Task>()
  for (const { id, label, offline } of hosts.value) {
    const front = id === chatId() && !!daemon.info
    const list = front ? undefined : activeHosts.get(id)?.list
    if (!front && !list) continue
    const source = list ?? daemon
    const info = source.info
    const items = list ? list.inbox?.items ?? parkedRows(list, offline) : inbox.value?.items ?? localRows.value.flatMap(row => row.value ?? [])
    for (const item of items) {
      const { kind, logicalId, session } = item
      if (kind !== 'waiting' && kind !== 'working' && kind !== 'error' && kind !== 'unread') continue
      if ((!logicalId && !session) || item.read || (front && deletionPending({ logicalId, session, file: '' }))) continue
      const key = logicalId ? id + ':id:' + logicalId : [id, 'handle', info?.pid, info?.startedAt, session].join(':')
      const previous = rows.get(key)
      if (previous && priority[previous.kind] <= priority[kind]) continue
      const brand = backendIdentityOf(info, item.backendId)
      const logo = brand?.logo
      rows.set(key, {
        ...item, kind, key, hostId: id, host: label, offline,
        title: oneLine(item.title) || t('Untitled session', '未命名会话'),
        summary: kind === 'working' ? undefined : truncate(oneLine(item.summary), 160),
        ...location(item.projectCwd || item.cwd, item.cwd, source.projects),
        backend: oneLine(brand?.name || item.backendId), logo: logo && resolveBrandMark(logo) ? logo : '',
        at: item.at ? item.at - (source.skew || 0) : 0,
        open: () => {
          if (offline) return
          const current = id === chatId()
          const currentInfo = current ? daemon.info : activeHosts.get(id)?.list?.info
          if (!logicalId && !sameDaemonInstance(info, currentInfo)) return
          if (!current) return openInboxChat(id, item)
          if (!isOpen() || !initialLive.value) return
          // A retained result may outlive its writer. Do not reopen a stale
          // live handle after a different list has replaced this row.
          const latest = inbox.value?.items.find(r => logicalId ? r.logicalId === logicalId : r.session === session)
          if (!logicalId && inbox.value && !latest) return
          cancelChatSwitch()
          openSession(latest ?? (inbox.value ? { ...item, session: undefined } : item))
        },
      })
    }
  }
  return Array.from(rows.values()).sort((a, b) => priority[a.kind] - priority[b.kind]
    || (a.kind === 'waiting' ? a.at - b.at : b.at - a.at)
    || a.key.localeCompare(b.key))
})

export const attentionCount = computed(() => tasks.value.filter(task => task.kind !== 'working').length)

export async function markTask(task: Task, read: boolean): Promise<Task> {
  const { hostId, logicalId, version } = task
  if (!logicalId || !version || task.offline || !hosts.value.some(h => h.id === hostId && !h.offline)) {
    throw new Error(t('This result is unavailable', '此结果不可用'))
  }
  const mark = hostId === chatId() ? (params: InboxMarkParams) => call(Methods.InboxMark, params)
    : activeHosts.get(hostId)?.mark
  if (!mark) throw new Error(t('Host offline', '主机已离线'))
  const result = await mark({ logicalId, version, read })
  // The authoritative feed can remove this row before the RPC resolves.
  // Preserve the returned token so that the selected row can still be undone.
  return { ...task, read: !!result.read, version: result.version }
}
