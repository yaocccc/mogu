import type { Item } from '@/protocol/types'
import { t } from './i18n'

/**
 * Status of a tool call. "interrupted": the call has no result and is no
 * longer running (the run was aborted or Pi exited before it returned).
 */
export type ToolStatus = 'running' | 'error' | 'done' | 'interrupted'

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
