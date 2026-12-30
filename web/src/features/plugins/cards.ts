import { oneLine } from '@/lib/format'
import { type DisplayAction, type DisplayBlock, type DisplayRow } from '@/protocol/types'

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

export function inspectBlocks(blocks: DisplayBlock[]): boolean {
  const actions = new Set<string>()
  function validAction(a: DisplayAction): boolean {
    if (!a || typeof a.id !== 'string' || !a.id.trim() || actions.has(a.id) ||
        typeof a.label !== 'string' || !oneLine(a.label)) return false
    actions.add(a.id)
    return true
  }

  function validRow(row: DisplayRow): boolean {
    if (row.action !== undefined && !validAction(row.action)) return false
    if (row.checked !== undefined && typeof row.checked !== 'boolean') return false
    return row.blocks === undefined || valid(row.blocks)
  }
  function valid(list: DisplayBlock[]): boolean {
    return keyed(list) && list.every(b => {
      if ((b.text !== undefined && typeof b.text !== 'string') || (b.label !== undefined && typeof b.label !== 'string')) return false
      if (b.action !== undefined && !validAction(b.action)) return false
      switch (b.kind) {
        case 'list':
          if (b.rows !== undefined && !keyed(b.rows)) return false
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
  return valid(blocks)
}
