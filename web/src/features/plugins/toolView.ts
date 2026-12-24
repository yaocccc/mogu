import { toRaw } from 'vue'
import { type DisplayBlock, type DisplayRow, type Item } from '@/protocol/types'
import { toolContent } from '@/stores/sessionHistory'
import type { Tab } from '@/stores/sessions'
import { inspectBlocks } from './cards'


export interface ToolLinks {
  targets: Map<string, string>
  open: (link: DisplayRow | DisplayBlock, trigger: HTMLElement) => void
}

// Keys, not positions, are the address across snapshots. A key must select
// exactly one control on the whole card, including inside nested lists.
export function toolTargets(item: Item) {
  const blocks = item.display?.blocks
  if (!blocks || !inspectBlocks(blocks)) return
  const targets = new Map<string, string>()
  function add({ key, action }: DisplayRow | DisplayBlock) {
    if (!action) return true
    if (!key?.trim() || targets.has(key)) return false
    targets.set(key, action.id)
    return true
  }
  function visit(list?: DisplayBlock[]): boolean {
    return !list || list.every(block => {
      if (block.kind === 'button') return add(block)
      if (block.kind === 'section') return visit(block.blocks)
      if (block.kind === 'tabs') return block.tabs!.every(tab => visit(tab.blocks))
      if (block.kind === 'list') return !block.rows || block.rows.every(row => add(row) && visit(row.blocks))
      return true
    })
  }
  if (visit(blocks) && targets.size) return targets
}

export function toolParent(tab: Tab, id: string) {
  const items = tab.snapshot?.items
  if (!items) return
  let match: Item | undefined
  for (let i = 0; i < items.length; i++) {
    const item = items[i]
    if (item.id !== id) continue
    if (match) return
    match = item
  }
  if (match) return toolContent(toRaw(match))
}
