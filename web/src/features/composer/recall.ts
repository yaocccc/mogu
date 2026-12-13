import type { Item } from '@/protocol/types'
import { cleanText } from '@/features/notices/notice'

export interface Recall {
  entries: string[] // original draft, then distinct user messages, newest first
  index: number
}

/** Like the TUI, only start from an empty input. Take one snapshot per
 * browse so streaming updates don't change the position under the cursor. */
export function recallStep(items: readonly Item[] | undefined, state: Recall | null, value: string, delta: -1 | 1): Recall | null {
  if (state && value === state.entries[state.index]) {
    return { entries: state.entries, index: Math.min(state.index - delta, state.entries.length - 1) }
  }
  if (delta > 0 || value.trim() || !items?.length) return null
  const messages = new Set<string>()
  for (let i = items.length - 1; i >= 0; i--) {
    const item = items[i]
    if (item.role !== 'user') continue
    const text = cleanText(item.text)
    if (text) messages.add(text)
  }
  return messages.size ? { entries: [value, ...messages], index: 1 } : null
}
