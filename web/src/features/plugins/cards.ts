import { oneLine } from '@/lib/format'
import { FeaturePluginBlocks, type DaemonInfo, type DisplayAction, type DisplayBlock, type DisplayRow, type PluginCard } from '@/protocol/types'

/** Only a published card supplies controls. Tools and read-only views do not. */
export interface DisplayControls {
  sidebar?: boolean
  disabled: boolean
  pending: Set<string>
  activate: (action: DisplayAction, event: MouseEvent) => void
}

function keyed(items: { key?: string }[]): boolean {
  if (!Array.isArray(items)) return false
  const seen = new Set<string>()
  for (const item of items) {
    if (!item || typeof item !== 'object') return false
    if (item.key === undefined) continue
    if (typeof item.key !== 'string' || !item.key || seen.has(item.key)) return false
    seen.add(item.key)
  }
  return true
}

// Index the actions of this snapshot, never commands, labels or array indices.
// Fall back as a unit if the structure or an action is ambiguous.
export function cardContent(card: PluginCard, info?: DaemonInfo | null) {
  if (!card.id || !info?.features?.includes(FeaturePluginBlocks) || !card.blocks?.length) return
  const index = inspectBlocks(card.blocks)
  if (!index) return
  const { actions, rows, checked, total, emptyList } = index
  // An empty checklist may have an explanatory text block. An empty list
  // inside another view must not hide its other content.
  const emptyChecklist = emptyList && !rows && !actions.size && card.blocks.every(b => b.kind === 'text' || b.kind === 'list')
  const progress = total || emptyChecklist ? checked + '/' + total : undefined
  const actionsEnabled = info.features.includes('pluginActionsV1')
  if (!actionsEnabled) actions.clear()
  return { blocks: card.blocks, actions, actionsEnabled, rows, progress, emptyChecklist }
}

export function inspectBlocks(blocks: DisplayBlock[]) {
  const actions = new Map<string, DisplayAction>()
  function publish(a: DisplayAction) {
    if (!a || typeof a.id !== 'string' || !a.id.trim() || actions.has(a.id) ||
        typeof a.label !== 'string' || !oneLine(a.label)) return false
    actions.set(a.id, a)
    return true
  }

  let checked = 0, total = 0, rows = 0, emptyList = false
  function validRow(row: DisplayRow): boolean {
    if (row.action !== undefined && !publish(row.action)) return false
    if (row.actions !== undefined && (!Array.isArray(row.actions) || !row.actions.every(publish))) return false
    rows++
    if (row.checked !== undefined) {
      if (typeof row.checked !== 'boolean') return false
      total++
      if (row.checked) checked++
    }
    return row.blocks === undefined || valid(row.blocks)
  }
  function valid(blocks: DisplayBlock[]): boolean {
    return keyed(blocks) && blocks.every(b => {
      if ((b.text !== undefined && typeof b.text !== 'string') || (b.label !== undefined && typeof b.label !== 'string')) return false
      if (b.action !== undefined && !publish(b.action)) return false
      switch (b.kind) {
        case 'list':
          if (b.rows !== undefined && !keyed(b.rows)) return false
          if (!b.rows?.length) emptyList = true
          return !b.rows || b.rows.every(validRow)
        case 'section': return b.blocks === undefined || valid(b.blocks)
        case 'tabs': return !!b.tabs?.length && keyed(b.tabs) &&
          b.tabs.every(tab => tab.key && typeof tab.title === 'string' && valid(tab.blocks))
        case 'meter': return typeof b.percent === 'number' && b.percent >= 0 && b.percent <= 100
        case 'table': return Array.isArray(b.table) && b.table.every(row => Array.isArray(row) && row.every(cell => typeof cell === 'string'))
        case 'button': return !!b.action
        case 'field': case 'line': case 'heading': case 'text': case 'code': case 'output': case 'markdown': return true
        default: return false
      }
    })
  }
  if (valid(blocks)) return { actions, rows, checked, total, emptyList }
}
