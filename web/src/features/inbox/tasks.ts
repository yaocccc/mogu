import { computed, shallowReactive, shallowRef } from 'vue'
import { hostPort } from '@/lib/daemonurl'
import { baseName, oneLine, trimDir, truncate } from '@/lib/format'
import { t } from '@/lib/i18n'
import { Methods, type InboxItem, type InboxMarkParams } from '@/protocol/types'
import { activeHosts } from '@/stores/active'
import { call, connection, isOpen } from '@/stores/connection'
import { daemon, inbox, initialLive } from '@/stores/daemon'
import { cancelChatSwitch, chatId, profileById, profileLabel, switchTo } from '@/stores/daemons'
import { openSession } from '@/stores/sessions'
import { projectName } from '@/stores/workspace'

const priority = { waiting: 0, error: 1, unread: 2, working: 3 }

export interface Task extends InboxItem {
  kind: keyof typeof priority
  key: string
  hostId: string
  host: string
  endpoint?: number | symbol
  offline: boolean
  project: string
  open: () => void
}

export const hosts = computed(() => {
  const front = chatId()
  const ids = new Set(activeHosts.keys())
  if (daemon.info) ids.add(front)
  const all = Array.from(ids, id => {
    const feed = activeHosts.get(id)
    const profile = profileById(id)
    const url = id === front ? connection.url : feed!.url
    const name = profile ? profileLabel(profile) : id === front ? daemon.info?.hostname : ''
    const offline = id === front ? !isOpen() || !initialLive.value : feed?.status !== 'online' || !feed.list
    const mark = id === front
      ? { endpoint: connection.generation, send: (params: InboxMarkParams) => call(Methods.InboxMark, params) }
      : feed?.mark
    return { id, label: oneLine(name) || hostPort(url) || t('Local host', '本机'), url, offline, mark: offline ? undefined : mark }
  })
  // Explicit aliases take precedence in profileLabel, even if they collide.
  const labels = all.map(h => h.label)
  for (const h of all) {
    if (labels.indexOf(h.label) !== labels.lastIndexOf(h.label)) h.label += ' (' + hostPort(h.url) + ')'
  }
  return all
})

export const tasks = computed<Task[]>(() => {
  const rows: Task[] = []
  const seen = new Set<string>()
  for (const { id, label, offline, mark } of hosts.value) {
    const front = id === chatId() && !!daemon.info
    const list = activeHosts.get(id)?.list
    const source = front ? daemon : list
    const items = front ? inbox.value?.items : list?.inbox?.items
    if (!source || !items) continue
    for (const item of items) {
      const { kind, logicalId, session, cwd, projectCwd } = item
      if (kind !== 'waiting' && kind !== 'working' && kind !== 'error' && kind !== 'unread') continue
      if (!logicalId && !session) continue
      const key = logicalId ? id + ':id:' + logicalId : [id, 'handle', source.info?.pid, source.info?.startedAt, session].join(':')
      if (seen.has(key)) continue
      seen.add(key)
      const root = projectCwd || cwd
      const tree = cwd && trimDir(cwd) !== trimDir(root) ? '/' + oneLine(baseName(cwd)) : ''
      rows.push({
        ...item, kind, key, hostId: id, host: label, offline, endpoint: mark?.endpoint,
        title: oneLine(item.title) || t('Untitled session', '未命名会话'),
        project: projectName(root, source.projects) + tree,
        summary: kind === 'working' ? undefined : truncate(oneLine(item.summary), 160),
        at: item.at ? item.at - (source.skew || 0) : 0,
        open() {
          const current = tasks.value.find(row => row.key === key)
          if (!current || current.offline) return
          if (id !== chatId()) return void switchTo(id, current).catch(() => {})
          cancelChatSwitch()
          openSession(current)
        },
      })
    }
  }
  return rows.sort((a, b) => priority[a.kind] - priority[b.kind]
    || (a.kind === 'waiting' ? a.at - b.at : b.at - a.at)
    || a.key.localeCompare(b.key))
})

export const attentionCount = computed(() => tasks.value.filter(task => task.kind !== 'working').length)

// Retain only a receipt, never the result or its socket. Each foreground
// generation and each authenticated observer has a distinct endpoint.
type ReadTarget = { hostId: string; logicalId: string; version: string; endpoint: number | symbol }
const lastRead = shallowRef<ReadTarget>()
const pending = shallowReactive(new Set<ReadTarget>())

// Manual and automatic reads can overlap while changing views.
export function marking(task: Pick<Task, keyof ReadTarget>) {
  for (const r of pending) {
    if (r.endpoint === task.endpoint && r.hostId === task.hostId && r.logicalId === task.logicalId && r.version === task.version) return true
  }
  return false
}

const marker = (hostId: string) => hosts.value.find(h => h.id === hostId)?.mark

export async function markRead(hostId: string, logicalId: string, version: string) {
  const mark = marker(hostId)
  if (!mark) throw new Error(t('Host offline', '主机已离线'))
  const target = { hostId, logicalId, version, endpoint: mark.endpoint }
  if (marking(target)) return
  pending.add(target)
  try {
    await mark.send({ logicalId, version })
    if (marker(hostId)?.endpoint === mark.endpoint) lastRead.value = target
  } finally {
    pending.delete(target)
  }
}

export async function markTask(task: Task) {
  const { hostId, logicalId, version } = task
  const current = tasks.value.find(row => row.key === task.key)
  if (!logicalId || !version || current?.version !== version || current.endpoint !== task.endpoint) {
    throw new Error(t('This result is unavailable', '此结果不可用'))
  }
  await markRead(hostId, logicalId, version)
}

export const canMarkUnread = computed(() => {
  const last = lastRead.value
  return !!last && marker(last.hostId)?.endpoint === last.endpoint
})

export async function markUnread() {
  const last = lastRead.value
  if (!last) return
  const mark = marker(last.hostId)
  if (mark?.endpoint !== last.endpoint) return
  lastRead.value = undefined
  await mark.send({ logicalId: last.logicalId, version: last.version, unread: true })
}
