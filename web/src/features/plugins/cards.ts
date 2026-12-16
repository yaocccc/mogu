import { oneLine } from '@/lib/format'
import type { PluginCard } from '@/protocol/types'

/** Count the same validated rows that will be rendered. An empty checklist
 * has no wire actions. Invalid or unsupported cards use plain text only. */
export function pluginRows(card: PluginCard, supported: boolean) {
  if (!supported || !card.id) return
  const rows = card.actions === undefined ? [] : card.actions
  if (!Array.isArray(rows) || rows.length > 10 || !rows.every(a =>
    a && typeof a.id === 'string' && a.id && typeof a.text === 'string' && oneLine(a.text) &&
    typeof a.label === 'string' && oneLine(a.label) &&
    (typeof a.checked === 'boolean' || (a.checked === undefined && card.checklist !== true)) &&
    (a.canUncheck === undefined || (typeof a.canUncheck === 'boolean' && typeof a.checked === 'boolean')) &&
    (a.deleteActionId === undefined || (typeof a.checked === 'boolean' && typeof a.deleteActionId === 'string' &&
      a.deleteActionId.length > 0 && a.deleteActionId.length <= 64 && a.deleteActionId !== a.id)))) return
  return rows.map(a => ({
    id: a.id, text: oneLine(a.text), label: oneLine(a.label), checked: a.checked,
    spans: a.spans, deleteActionId: a.deleteActionId,
    readOnly: a.checked === true && a.canUncheck !== true,
  }))
}

export function checklistProgress(card: PluginCard, supported: boolean): string | undefined {
  if (card.checklist !== true) return
  const rows = pluginRows(card, supported)
  if (rows) return rows.filter(a => a.checked).length + '/' + rows.length
}
