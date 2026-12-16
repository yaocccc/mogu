import { computed, ref, watch } from 'vue'
import { oneLine, plainLines } from '@/lib/format'
import { t } from '@/lib/i18n'
import { pluginSidebarOf } from '@/stores/daemon'
import { sidebarVisible, widgetTitle } from '@/stores/pluginWidgets'
import { loadPref, prefKey, savePref, usePref } from '@/stores/prefs'
import { readJSON, writeJSON } from '@/lib/storage'
import { browsing, pinned } from '@/stores/workspace'
import { connection } from '@/stores/connection'
import { RECENT_PREVIEW } from './history'
import { checklistProgress } from '../plugins/cards'

export const foldedSections = usePref('sidebar.folded', { recent: false, active: false }, v =>
  !!v && typeof v === 'object' && 'active' in v && typeof v.active === 'boolean' && 'recent' in v && typeof v.recent === 'boolean')
export const foldedChecklists = usePref<string[]>('sidebar.foldedChecklists', [], Array.isArray)

// Keep the same validated display data for the list and the legacy registry.
export const sidebarCards = computed(() => {
  const info = browsing.value.info
  const actions = info?.features?.includes('pluginActionsV1') === true
  return pluginSidebarOf(info).map(card => ({
    card, id: card.id, title: oneLine(card.title), lines: plainLines(card.text).split('\n').slice(0, 4),
    progress: checklistProgress(card, actions),
  })).filter(c => c.lines.some(line => line.trim()))
})

const labels = computed(() => {
  const names = new Map([
    ['active', t('Active', '活跃会话')], ['recent', t('Recent', '最近会话')],
    ['divider', t('Top and bottom divider', '上下分隔线')],
  ])
  const widgets = browsing.value.info?.pluginWidgets
  // Registrations may have no current content. Older daemons send only cards.
  if (Array.isArray(widgets)) for (const w of widgets) {
    if (w?.kind !== 'sidebar' || !w.id || typeof w.id !== 'string' || typeof w.title !== 'string') continue
    names.set('sidebar:' + w.id, oneLine(widgetTitle(w)) || w.id)
  }
  for (const c of sidebarCards.value) {
    const key = 'sidebar:' + c.id
    if (!names.has(key)) names.set(key, c.id === 'todo.tasks' ? t('Todo', '待办事项') : c.title || c.id)
  }
  return names
})

const key = 'sidebar.sectionOrder'
export function normalizeOrder(raw: unknown): string[] {
  const ids = new Set<string>()
  if (Array.isArray(raw)) for (const id of raw) {
    if (id === 'active' || id === 'recent' || id === 'divider' || (typeof id === 'string' && id.startsWith('sidebar:'))) ids.add(id)
    if (id === 'todo') ids.add('sidebar:todo.tasks')
  }
  if (!ids.has('active') || !ids.has('recent')) return ['active', 'recent', 'divider']
  const order = [...ids]
  if (!ids.has('divider')) order.splice(order.indexOf('recent') + 1, 0, 'divider')
  return order
}

const saved = ref(normalizeOrder(loadPref(key, [])))
function save(order: string[]) {
  saved.value = order
  savePref(key, order)
}

// Record first sight, not daemon sort order. An absent or hidden module keeps
// its slot; a genuinely new one always follows the divider and all known rows.
watch(labels, names => {
  const known = new Set(saved.value)
  const added = [...names.keys()].filter(id => !known.has(id))
  if (added.length) save([...saved.value, ...added])
}, { immediate: true })

export const sections = computed(() => saved.value.flatMap(id => {
  const label = labels.value.get(id)
  if (!label || (id.startsWith('sidebar:') && !sidebarVisible(id.slice(8)))) return []
  return [{ id, label }]
}))

// Only remember geometry, never session names, paths, tasks or plugin text.
// Positions and folds are browser preferences; the rendered cards vary by host.
const shapeKey = 'sidebar.skeleton'
const workspaceURL = computed(() => pinned.value?.url || connection.url)
interface Shape {
  active: number
  cards: { id: string; rows: number; checklist: boolean }[]
}
function readShape(): Shape {
  const value = readJSON<Shape | null>(prefKey(shapeKey, 'daemon', workspaceURL.value), null)
  if (!value || !Number.isInteger(value.active) || value.active < 0 || value.active > 10 || !Array.isArray(value.cards)) {
    return { active: 2, cards: [] }
  }
  return {
    active: value.active,
    cards: value.cards.filter(c => c && typeof c.id === 'string' && typeof c.checklist === 'boolean' &&
      Number.isInteger(c.rows) && c.rows >= 0 && c.rows <= 10),
  }
}

export function rememberSidebarShape(activeCount: () => number) {
  watch([workspaceURL, (): Shape | null => {
    if (!browsing.value.loaded || !browsing.value.info || connection.state !== 'open') return null
    return {
      active: Math.min(10, activeCount()),
      cards: sidebarCards.value.map(c => ({
        id: c.id, checklist: c.progress !== undefined,
        rows: Math.min(10, c.card.actions?.length || c.lines.length),
      })),
    }
  }], ([url, shape], [previousURL, previous]) => {
    if (!url || !shape || (url === previousURL && JSON.stringify(shape) === JSON.stringify(previous))) return
    writeJSON(prefKey(shapeKey, 'daemon', url), shape)
  }, { immediate: true })
}

export function skeletonSections() {
  const shape = readShape()
  const rows: { id: string; kind: 'divider' | 'active' | 'recent' | 'checklist' | 'plugin'; rows: number }[] = []
  for (const id of saved.value) {
    if (id === 'divider') rows.push({ id, kind: 'divider', rows: 0 })
    else if (id === 'recent' || id === 'active') {
      if (id === 'active' && !shape.active) continue
      rows.push({ id, kind: id, rows: foldedSections.value[id] ? 0 : id === 'recent' ? RECENT_PREVIEW + 1 : shape.active })
    } else {
      const card = shape.cards.find(c => 'sidebar:' + c.id === id)
      if (!card || !sidebarVisible(card.id)) continue
      rows.push({
        id, kind: card.checklist ? 'checklist' : 'plugin',
        rows: card.checklist && foldedChecklists.value.includes(card.id) ? 0 : card.rows,
      })
    }
  }
  return rows
}

export function cachedActiveRows() {
  return readShape().active
}

export function moveSection(id: string, target: string) {
  const next = [...saved.value]
  const from = next.indexOf(id), to = next.indexOf(target)
  if (from < 0 || to < 0 || from === to) return
  next.splice(from, 1)
  next.splice(to, 0, id)
  save(next)
}
