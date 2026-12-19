import { plainLines } from '@/lib/format'
import type { DisplayBlock, DisplayRow } from '@/protocol/types'
import { displayCell, displayText } from './display'

function rowText(row: DisplayRow): string {
  return [displayText(row.spans), displayText(row.hint), displayText(row.meta), ...fields(row.blocks)].join('\n')
}

function fields(blocks?: DisplayBlock[]): string[] {
  const text: string[] = []
  for (const b of blocks ?? []) {
    text.push(plainLines(b.label), displayText(b.spans, b.text))
    if (b.percent != null) text.push(b.percent + '%')
    if (b.kind === 'table') for (const cells of b.table ?? []) for (const cell of cells) text.push(displayCell(cell))
    if (b.kind === 'list') for (const row of b.rows ?? []) text.push(rowText(row))
    if (b.kind === 'section') text.push(...fields(b.blocks))
    if (b.kind === 'tabs') for (const tab of b.tabs ?? []) text.push(tab.title, ...fields(tab.blocks))
  }
  return text
}

/** Index the active page once. Search includes folded content without
 * mounting each row's detail or reformatting it on every keypress. */
export function browsePage(blocks: DisplayBlock[]) {
  const index = new Map<DisplayRow, string>()
  function collect(list: DisplayBlock[]) {
    for (const b of list) {
      if (b.kind === 'section' && b.blocks) collect(b.blocks)
      if (b.kind === 'list') for (const row of b.rows ?? []) {
        if (row.checked === undefined) index.set(row, rowText(row).toLowerCase())
      }
    }
  }
  collect(blocks)
  return {
    count: index.size,
    search(query: string) {
      const needle = query.trim().toLowerCase()
      const items: DisplayRow[] = []
      const positions = new Map<DisplayRow, number>()
      for (const [row, text] of index) {
        if (needle && !text.includes(needle)) continue
        positions.set(row, items.length)
        items.push(row)
      }
      function filter(list: DisplayBlock[]): DisplayBlock[] {
        return list.map(b => {
          if (b.kind === 'list' && b.rows) return { ...b, rows: b.rows.filter(row => !index.has(row) || positions.has(row)) }
          if (b.kind === 'section' && b.blocks) return { ...b, collapsed: false, blocks: filter(b.blocks) }
          return b
        })
      }
      return { items, positions, blocks: needle ? filter(blocks) : blocks }
    },
  }
}
