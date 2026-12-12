import type { ToolCardProps } from '@/ext'
import { inspectTool } from '@/stores/ui'
import { summary } from './sections'
import ToolDetailPage from './ToolDetailPage.vue'

/**
 * openToolPage shows a tool's details page. From a read-only recording (a
 * Worker task page) it opens on top, so Back returns to the recording; from
 * a session it replaces the pane's pages.
 */
export function openToolPage(p: ToolCardProps): void {
  inspectTool(p, summary(p.item), ToolDetailPage)
}
