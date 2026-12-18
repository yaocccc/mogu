import type { Item } from '@/protocol/types'
import { t } from './i18n'

/**
 * Status of a tool call. "interrupted": the call has no result and is no
 * longer running (the run was aborted or Pi exited before it returned).
 */
export type ToolStatus = 'running' | 'error' | 'done' | 'interrupted'

// A running projection is already the daemon's card for this revision.
// Only explicit detail reads need the (potentially very large) raw item.
export function deferredCard(item: Item): boolean {
  const d = item.display
  return !!(item.deferredBytes && item.deferredBytes > 0 && item.running && !item.historyGap && !item.toolSummary &&
    (item.role === 'tool' || item.role === 'toolResult') && d?.plugin &&
    (d.title?.length || d.badge?.length || d.blocks?.length || d.timer))
}

export function toolStatus(item: Item): ToolStatus {
  if (item.error) return 'error'
  if (item.running) return 'running'
  if (item.hasResult) return 'done'
  return 'interrupted'
}

export function statusTitle(status: ToolStatus) {
  if (status === 'running') return t('Running', '运行中')
  if (status === 'error') return t('Failed', '失败')
  if (status === 'done') return t('Done', '完成')
  return t('No result (interrupted)', '没有结果（已中断）')
}
