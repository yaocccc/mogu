import { computed, watch, watchEffect, type Ref } from 'vue'
import { knownSummaryTitle, oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import type { SessionSummary } from '@/protocol/types'
import { liveTitle, workStatus } from '@/stores/active'
import { daemon } from '@/stores/daemon'
import { activeTab } from '@/stores/sessions'
import { useSessionPages } from '../sidebar/list'

function status(live?: string, dispatch?: string) {
  if (live === 'waiting') return { label: t('Waiting', '待应答'), tone: 'text-warning' }
  if (live === 'working') return { label: t('Running', '运行中'), tone: 'text-accent' }
  switch (live === 'error' ? 'failed' : dispatch) {
    case 'completed': return { label: t('Completed', '已完成'), tone: 'text-status-done' }
    case 'failed': return { label: t('Failed', '失败'), tone: 'text-danger' }
    case 'interrupted': return { label: t('Interrupted', '已中断'), tone: 'text-muted' }
    default: return { label: t('Pending', '待定'), tone: 'text-muted' }
  }
}

// With no plugin, the first page determines whether the header needs a trigger.
// Live pushes update the rows locally, independently of plugin/transcript reads.
export function useSubtasks(enabled: Ref<boolean>, open: Ref<boolean>) {
  const list = useSessionPages('subtasks')
  const parent = computed(() => {
    const tab = activeTab.value
    return enabled.value && !tab?.delegatedBy ? tab?.logicalId : undefined
  })
  watch([parent, () => daemon.historyVersion], ([id], [previous]) => {
    if (!id) list.reset()
    else if (id !== previous) void list.start({ delegatedBy: id })
    else void list.refresh() // The list coalesces hints during an outstanding read.
  }, { immediate: true })
  watchEffect(() => {
    if (open.value && list.next.value && !list.busy.value && !list.error.value) void list.more()
  })
  const tasks = computed(() => {
    const id = parent.value
    if (!id) return []
    const rows = new Map<string, SessionSummary>()
    for (const row of list.sessions.value) {
      if (row.logicalId && row.delegatedBy === id) rows.set(row.logicalId, row)
    }
    const live = new Map(daemon.live.filter(s => s.logicalId && s.delegatedBy === id).map(s => [s.logicalId!, s]))
    for (const [key, s] of live) if (!rows.has(key)) rows.set(key, s)
    return [...rows].map(([logicalId, row]) => {
      const s = live.get(logicalId)
      const title = knownSummaryTitle(row) || oneLine(liveTitle(s)) || t('Untitled subtask', '未命名子任务')
      return { logicalId, delegatedBy: id, title, ...status(workStatus(s) ?? row.status, row.lastDispatch) }
    })
  })
  return { tasks, list }
}
