import type { Widget } from '@/protocol/types'
import { oneLine, plainLines } from '@/lib/format'

/**
 * Extension statuses and widgets as plain text. Extensions may send
 * terminal colors or control characters; none of that reaches the page.
 */

/** plainKeepSpaces removes escapes and control characters but keeps spacing (tabs become spaces). */
export function plainKeepSpaces(s: string | undefined | null): string {
  return plainLines((s ?? '').replace(/\t/g, '    ')).replace(/\n/g, '').replace(/\s+$/, '')
}

export interface StatusText {
  key: string
  text: string
}

/** extensionStatuses lists the non-empty statuses sorted by key, as the TUI shows them. */
export function extensionStatuses(statuses: Record<string, string> | undefined | null): StatusText[] {
  if (!statuses) return []
  return Object.keys(statuses)
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
    .map((key) => ({ key, text: oneLine(statuses[key]) }))
    .filter((s) => s.text)
}

/**
 * widgetLines joins the lines of the widgets of one placement in order.
 * Widgets without a placement belong above the editor.
 */
export function widgetLines(widgets: readonly Widget[] | undefined | null, placement: 'aboveEditor' | 'belowEditor'): string[] {
  return (widgets ?? [])
    .filter((w) => (w.placement === 'belowEditor' ? 'belowEditor' : 'aboveEditor') === placement)
    .flatMap((w) => (w.lines ?? []).map((l) => plainKeepSpaces(l)))
}
