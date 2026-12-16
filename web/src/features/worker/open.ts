import type { Item } from '@/protocol/types'
import { openInspector } from '@/stores/ui'
import { t } from '@/lib/i18n'
import { truncate } from '@/lib/format'
import type { WorkerTask } from './model'
import WorkerTaskPage from './WorkerTaskPage.vue'

export interface OpenTaskOptions {
  /** The worker tool item of the batch. */
  item: Item
  task: WorkerTask
  /** Session handle of the transcript showing the card ('' in recordings). */
  session: string
  /** The card is inside a read-only recording (a nested Worker task). */
  nested: boolean
}

/** pageKey identifies a task page: opening it again replaces the content. */
export function pageKey(itemId: string, task: WorkerTask): string {
  return 'worker-task:' + itemId + ':' + task.index + ':' + task.position
}

let opened = 0

/**
 * openTask shows one task's own conversation in the details pane. Every
 * open mounts a new page (its own key), so opening the task again after its
 * connection or binding changed reads it afresh instead of reusing the old
 * page and its revision.
 */
export function openTask(o: OpenTaskOptions): void {
  const title = o.task.title || o.task.objective || t('Task ' + (o.task.position + 1), '任务 ' + (o.task.position + 1))
  openInspector({
    key: pageKey(o.item.id, o.task) + '#' + ++opened,
    title: truncate(title, 80),
    component: WorkerTaskPage,
    props: { item: o.item, session: o.session, index: o.task.index, position: o.task.position, nested: o.nested },
  })
}
