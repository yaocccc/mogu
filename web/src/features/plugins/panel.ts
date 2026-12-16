import { oneLine, plainLines } from '@/lib/format'
import type { PluginPanel, PluginPanelBlock, PluginPanelItem, PluginPanelTab } from '@/protocol/types'

const label = (s: unknown) => typeof s === 'string' ? oneLine(s) : ''

function blocks(list?: PluginPanelBlock[]): PluginPanelBlock[] {
  const out: PluginPanelBlock[] = []
  if (!Array.isArray(list)) return out
  for (const block of list) {
    const kind = block?.kind
    if (kind === 'table') {
      const rows = block.rows
      if (Array.isArray(rows) && rows.every(Array.isArray) && rows[0]?.length) {
        out.push({ kind, rows: rows.map(row => row.map(label)) })
      }
    } else if (kind === 'meter') {
      const value = Number.isFinite(block.value) ? Math.max(0, Math.min(1, block.value!)) : 0
      out.push({ kind, text: label(block.text), value, spans: block.spans })
    } else if (kind === 'heading' || kind === 'text') {
      const text = kind === 'text' && typeof block.text === 'string' ? plainLines(block.text) : label(block.text)
      if (text.trim()) out.push({ kind, text, spans: block.spans })
    }
  }
  return out
}

/** Normalize the one-shot document once, before it reaches any view or accessible label. */
export function panelDocument(panel: PluginPanel): PluginPanel | undefined {
  const title = label(panel.title)
  if (!title || !Array.isArray(panel.tabs)) return
  const tabs: PluginPanelTab[] = []
  for (const tab of panel.tabs) {
    const title = label(tab?.title)
    if (!title) continue
    const items: PluginPanelItem[] = []
    if (Array.isArray(tab.items)) {
      for (const item of tab.items) {
        const title = label(item?.title)
        const detail = blocks(item?.detail)
        if (title && detail.length) items.push({ title, value: label(item.value), detail })
      }
    }
    const summary = blocks(tab.blocks)
    if (summary.length || items.length) tabs.push({ title, blocks: summary, items })
  }
  if (tabs.length) return { title, tabs }
}
