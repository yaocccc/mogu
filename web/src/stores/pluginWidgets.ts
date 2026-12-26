import { computed, ref } from 'vue'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { registerTestReset } from '@/lib/testReset'
import type { PluginWidget } from '@/protocol/types'
import { daemon } from './daemon'
import { loadPref, savePref } from './prefs'

export type DashboardPluginId = `card:${string}` | `meter:${string}`

const pluginID = /^[a-z][a-zA-Z0-9_-]{0,31}$/
const cardID = /^[a-z][a-zA-Z0-9_-]{0,31}\.[a-z][a-z0-9_-]{0,31}$/

export function isDashboardPluginId(id: string): id is DashboardPluginId {
  return (id.startsWith('card:') && cardID.test(id.slice(5))) ||
    (id.startsWith('meter:') && pluginID.test(id.slice(6)))
}

export function widgetTitle(w: PluginWidget): string {
  return t(w.title, w.titleZh || w.title)
}


export type ConfigurableWidget = PluginWidget & { kind: Exclude<PluginWidget['kind'], 'summary'> }

// The registry can contain an empty meter or an empty sidebar checklist.
// A rendered snapshot must never bring an unloaded registration back.
const registrations = computed(() => {
  const raw = daemon.info?.pluginWidgets
  const out = new Map<string, ConfigurableWidget>()
  const summaries = new Map<string, PluginWidget>()
  for (const w of Array.isArray(raw) ? raw : []) {
    if (!w || typeof w.id !== 'string' || typeof w.title !== 'string' || typeof w.kind !== 'string') continue
    const title = oneLine(w.title)
    if (!title) continue
    const titleZh = typeof w.titleZh === 'string' ? oneLine(w.titleZh) : ''
    // Summary is one ordered surface, never a configurable widget.
    if (w.kind === 'summary') {
      if (!cardID.test(w.id) || summaries.has(w.id)) continue
      const emptyText = typeof w.emptyText === 'string' ? oneLine(w.emptyText) : ''
      summaries.set(w.id, { kind: w.kind, id: w.id, title, titleZh, emptyText, countRows: w.countRows === true })
      continue
    }
    const key = w.kind + ':' + w.id
    if (out.has(key) || !(w.kind === 'sidebar' ? cardID.test(w.id) : isDashboardPluginId(key))) continue
    out.set(key, { kind: w.kind, id: w.id, title, titleZh })
  }
  return { widgets: out, summaries }
})

export const pluginWidgets = computed(() => registrations.value.widgets)
export const summaryWidgets = computed(() => registrations.value.summaries)

const SIDEBAR_KEY = 'hiddenPluginSidebar'
function readHiddenSidebar(): Set<string> {
  const stored = loadPref<unknown>(SIDEBAR_KEY, [])
  return new Set<string>(Array.isArray(stored) ? stored.filter(s => typeof s === 'string' && cardID.test(s)) : [])
}
const hiddenSidebar = ref(readHiddenSidebar())
export const sidebarVisible = (id: string) => !hiddenSidebar.value.has(id)

export function toggleSidebarWidget(id: string): void {
  if (!cardID.test(id)) return
  if (sidebarVisible(id)) hiddenSidebar.value.add(id)
  else hiddenSidebar.value.delete(id)
  savePref(SIDEBAR_KEY, [...hiddenSidebar.value])
}

registerTestReset(() => {
  hiddenSidebar.value = readHiddenSidebar()
})
