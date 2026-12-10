import type { Widget } from '@/protocol/types'
import { plainLine } from './notice'

/**
 * Extension statuses and widgets as plain text. Pi extensions may send
 * terminal colors or control characters; none of that reaches the page.
 */

// eslint-disable-next-line no-control-regex
const ESCAPES = /\u001b\[[0-?]*[ -/]*[@-~]|\u001b\][^\u0007\u001b]*(?:\u0007|\u001b\\)?|\u001b[@-Z\\-_]|[\u0000-\u0008\u000a-\u001f\u007f\u0080-\u009f]/g

/** plainKeepSpaces removes escapes and control characters but keeps spacing (tabs become spaces). */
export function plainKeepSpaces(s: string | undefined | null): string {
  return (s ?? '').replace(/\t/g, '    ').replace(ESCAPES, '').replace(/\s+$/, '')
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
    .map((key) => ({ key, text: plainLine(statuses[key]) }))
    .filter((s) => s.text)
}

/**
 * widgetLines joins the lines of the widgets of one placement in order.
 * Widgets without a placement belong above the editor (Pi's default).
 */
export function widgetLines(widgets: readonly Widget[] | undefined | null, placement: 'aboveEditor' | 'belowEditor'): string[] {
  const out: string[] = []
  for (const w of widgets ?? []) {
    const where = w.placement === 'belowEditor' ? 'belowEditor' : 'aboveEditor'
    if (where !== placement) continue
    for (const l of w.lines ?? []) out.push(plainKeepSpaces(l))
  }
  return out
}
