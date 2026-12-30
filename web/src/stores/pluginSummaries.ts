import { computed } from 'vue'
import { oneLine } from '@/lib/format'
import type { PluginSummary } from '@/protocol/types'
import { daemon } from './daemon'

const summaryID = /^[a-z][a-zA-Z0-9_-]{0,31}\.[a-z][a-z0-9_-]{0,31}$/

export const pluginSummaries = computed(() => {
  const raw = daemon.info?.pluginSummaries
  const summaries = new Map<string, PluginSummary>()
  for (const s of Array.isArray(raw) ? raw : []) {
    if (!s || typeof s.id !== 'string' || typeof s.title !== 'string') continue
    const title = oneLine(s.title)
    if (!title || !summaryID.test(s.id) || summaries.has(s.id)) continue
    const emptyText = typeof s.emptyText === 'string' ? oneLine(s.emptyText) : ''
    summaries.set(s.id, { id: s.id, title, emptyText, countRows: s.countRows === true })
  }
  return summaries
})
