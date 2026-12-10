import { registerRegion, registerToolCard } from '@/ext'
import InspectorFrame from './InspectorFrame.vue'
import ToolSummaryCard from './ToolSummaryCard.vue'
import ToolDetailPage from './ToolDetailPage.vue'
import { DETAIL_PAGES } from './sections'

/**
 * The details pane (pages opened with openInspector / pushInspector) and
 * the cards and details pages of ask_question, update_plan, web_search,
 * fetch_content, source_check, get_search_content and obs_recall.
 */
export function install(): void {
  registerRegion('inspector', InspectorFrame)
  for (const name of Object.keys(DETAIL_PAGES)) registerToolCard(name, { card: ToolSummaryCard, detail: ToolDetailPage, order: 10 })
}
