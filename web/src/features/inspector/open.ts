import type { ToolCardProps } from '@/ext'
import { openInspector, pushInspector } from '@/stores/ui'
import { truncate } from '@/lib/format'
import { t } from '@/lib/i18n'
import { summary } from './sections'
import ToolDetailPage from './ToolDetailPage.vue'

/**
 * openToolPage shows a tool's details page. From a read-only recording (a
 * Worker task page) it opens on top, so Back returns to the recording; from
 * a session it replaces the pane's pages.
 */
export function openToolPage(p: ToolCardProps): void {
  const name = p.item.toolName || t('Tool', '工具')
  const text = summary(p.item)
  const spec = {
    key: 'tool:' + p.item.id,
    title: text ? name + ' · ' + truncate(text, 60) : name,
    component: ToolDetailPage,
    props: { item: p.item, tab: p.tab, session: p.session, readonly: p.readonly },
  }
  if (p.readonly && !p.tab) pushInspector(spec)
  else openInspector(spec)
}
