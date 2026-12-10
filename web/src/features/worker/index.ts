import { registerRegion, registerToolCard } from '@/ext'
import WorkerCard from './WorkerCard.vue'
import CodemodeWorkers from './CodemodeWorkers.vue'

/**
 * Worker batches: a card per batch whose task rows open each task's own
 * conversation (session.workerTranscript) read-only in the details pane,
 * falling back to the task's brief details when it cannot be read. The
 * rows are the way in; the card has no separate "View" page.
 *
 * worker() calls inside codemode scripts are formatted on the codemode
 * details page (region 'tool.codemode.detail', drawn by the tools feature).
 */
export function install(): void {
  registerToolCard('worker', { card: WorkerCard, order: 10 })
  registerRegion('tool.codemode.detail', CodemodeWorkers)
}
