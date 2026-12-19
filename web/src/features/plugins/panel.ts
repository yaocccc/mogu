import { oneLine, plainLines } from '@/lib/format'
import type { PluginPanel, PluginPanelBlock } from '@/protocol/types'

// A pre-blocks daemon can still return a panel. Keep the contents readable,
// but never turn its tabs, items or styling into controls.
export function legacyText(panel: PluginPanel): string {
  const lines: string[] = []
  const label = (s: unknown) => typeof s === 'string' ? oneLine(s) : ''
  function append(blocks?: PluginPanelBlock[]) {
    if (!Array.isArray(blocks)) return
    for (const b of blocks) {
      if (b?.kind === 'table' && Array.isArray(b.rows)) {
        for (const row of b.rows) if (Array.isArray(row)) lines.push(row.map(label).join(' · '))
      } else if (b?.kind === 'meter') {
        const fraction = Number.isFinite(b.value) ? Math.max(0, Math.min(1, b.value!)) : 0
        lines.push(`${label(b.text)} ${Math.round(fraction * 100)}%`)
      } else if ((b?.kind === 'text' || b?.kind === 'heading') && typeof b.text === 'string') {
        lines.push(plainLines(b.text))
      }
    }
  }
  if (Array.isArray(panel.tabs)) for (const tab of panel.tabs) {
    lines.push(label(tab?.title))
    append(tab?.blocks)
    if (Array.isArray(tab?.items)) for (const item of tab.items) {
      lines.push([label(item?.title), label(item?.value)].filter(Boolean).join(' · '))
      append(item?.detail)
    }
  }
  return lines.join('\n').trim()
}
