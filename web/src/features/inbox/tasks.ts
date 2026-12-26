import { computed } from 'vue'
import { hostPort } from '@/lib/daemonurl'
import { baseName, oneLine, trimDir, truncate } from '@/lib/format'
import { t } from '@/lib/i18n'
import type { Dialog, ProjectRef } from '@/protocol/types'
import { activeHosts, workKey, workStatus } from '@/stores/active'
import { cancelChatSwitch, chatId, profileById, profileLabel, switchTo } from '@/stores/daemons'
import { activate, isBusy, isDraft, sessions, tabLive, tabProjectCwd, tabTime, tabTitle } from '@/stores/sessions'
import { projectName } from '@/stores/workspace'
import { deletionPending } from '../sidebar/actions'
import { stateOf } from '../sidebar/history'

export interface Task {
  key: string
  kind: 'waiting' | 'unread' | 'working'
  title: string
  project: string
  cwd: string
  host: string
  at: number
  preview: string
  open: () => void
}

const priority = { waiting: 0, unread: 1, working: 2 }

function hostName(id: string) {
  if (activeHosts.size < 2) return ''
  const profile = profileById(id)
  return oneLine(profile ? profileLabel(profile) : hostPort(activeHosts.get(id)?.url || ''))
}

function location(root: string, cwd: string, projects?: ProjectRef[]) {
  const project = projectName(root, projects)
  const tree = cwd && trimDir(cwd) !== trimDir(root) ? oneLine(baseName(cwd)) : ''
  return { project: tree ? project + '/' + tree : project, cwd: oneLine(cwd) }
}

function preview(kind: Task['kind'], update?: string, dialog?: Dialog) {
  const form = dialog?.questionnaire
  const text = kind === 'waiting' ? form?.questions[form.active]?.question || dialog?.title || dialog?.message || form?.message
    : kind === 'unread' ? update : ''
  return truncate(oneLine(text?.slice(0, 512)), 160)
}

export const tasks = computed<Task[]>(() => {
  const rows: Task[] = []
  const front = chatId()
  const host = hostName(front)
  for (const tab of sessions.tabs) {
    const meta = tab.snapshot?.meta
    const live = tab.summary ?? tabLive(tab)
    if (isDraft(tab) || tab.importingFile || meta?.hidden || live?.hidden) continue
    const kind = stateOf(workStatus(meta ?? live), meta?.dialogs?.length)
      || (isBusy(tab) || tab.sending ? 'working' : tab.unread ? 'unread' : '')
    if (!kind || deletionPending(tab)) continue
    // Streaming text isn't a preview until there is an unread result.
    const last = kind === 'unread' ? tab.snapshot?.items.at(-1) : undefined
    const update = meta?.error || live?.error || (last?.role === 'assistant' ? last.text : '')
    rows.push({
      key: front + ':' + tab.id, kind, host, at: tabTime(tab), title: oneLine(tabTitle(tab)),
      ...location(tabProjectCwd(tab), meta?.cwd || tab.cwd),
      preview: preview(kind, update, meta?.dialogs?.[0]),
      open: () => { cancelChatSwitch(); activate(tab.id) },
    })
  }
  for (const [id, feed] of activeHosts) {
    if (id === front || !feed.list) continue
    const host = hostName(id)
    for (const item of feed.list.rows) {
      if (item.live?.hidden) continue
      const kind = (feed.status === 'online' && stateOf(item.status)) || (item.unread ? 'unread' : '')
      if (!kind) continue
      rows.push({
        key: id + ':' + workKey(item), kind, host, at: item.at || 0,
        title: oneLine(item.title) || oneLine(baseName(item.file)) || t('Untitled session', '未命名会话'),
        ...location(item.projectCwd || item.cwd, item.cwd, feed.list.projects),
        preview: preview(kind, item.live?.error),
        open: () => { void switchTo(id, item).catch(() => {}) },
      })
    }
  }
  return rows.sort((a, b) => priority[a.kind] - priority[b.kind] || b.at - a.at)
})

export const attentionCount = computed(() => tasks.value.filter(task => task.kind !== 'working').length)
