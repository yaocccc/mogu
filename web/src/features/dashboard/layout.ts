import { computed, reactive } from 'vue'
import { isDashboardPluginId, LEGACY_QUOTA_PLUGIN, pluginWidgets, QUOTA_PLUGIN, widgetTitle, type DashboardPluginId } from '@/stores/pluginWidgets'
import { loadPref, savePref } from '@/stores/prefs'
import { t } from '@/lib/i18n'

/**
 * Dashboard preferences of this browser (like the terminal client's
 * tui.json "dashboard" and "dashboardWelcome"): which widgets show, in which
 * order, and the welcome heading. Stored in localStorage; every client keeps
 * its own.
 */

/** The public tuple also fixes the default order after a layout reset. */
export const WIDGET_IDS = [
  'activity', 'today', 'worktree', 'model-usage', 'token-usage',
  'project-activity', 'weekly-activity', 'keyboard-shortcuts',
] as const
export type BuiltinId = (typeof WIDGET_IDS)[number]
export type WidgetId = BuiltinId | DashboardPluginId
const LEGACY_METERS = 'plugin-meters'
const QUOTA_METER = `meter:${QUOTA_PLUGIN}` as const
const LEGACY_QUOTA_METER = `meter:${LEGACY_QUOTA_PLUGIN}` as const

/** Title, icon and whether a widget needs the history scan. */
export const widgets = {
  activity: { title: () => t('Activity', '活动'), icon: 'calendar', history: true },
  today: { title: () => t('Today', '今日'), icon: 'sun', history: true },
  worktree: { title: () => t('Worktree', '工作区'), icon: 'branch', history: false },
  'model-usage': { title: () => t('Model usage', '模型使用'), icon: 'cpu', history: true },
  'token-usage': { title: () => t('Token usage', 'Token 用量'), icon: 'coins', history: true },
  'project-activity': { title: () => t('Project activity', '项目活动'), icon: 'folder', history: true },
  'weekly-activity': { title: () => t('Weekly activity', '每周活动'), icon: 'chart', history: true },
  'keyboard-shortcuts': { title: () => t('Shortcuts', '快捷键'), icon: 'keyboard', history: false },
} as const satisfies Record<BuiltinId, { title: () => string; icon: string; history: boolean }>
export const HISTORY_WIDGETS: readonly BuiltinId[] = WIDGET_IDS.filter(id => widgets[id].history)
export function isBuiltin(id: string): id is BuiltinId {
  return Object.hasOwn(widgets, id)
}

const titles = computed(() => {
  const names = new Map<string, string>()
  const counts = new Map<string, number>()
  for (const id of WIDGET_IDS) counts.set(widgets[id].title(), 1)
  for (const [key, widget] of pluginWidgets.value) {
    if (widget.kind === 'sidebar') continue
    const title = widgetTitle(widget)
    names.set(key, title)
    counts.set(title, (counts.get(title) ?? 0) + 1)
  }
  for (const [key, title] of names) {
    if (counts.get(title)! > 1) names.set(key, key.split(':')[1] + ' · ' + title)
  }
  return names
})

export function widgetName(id: WidgetId): string {
  return isBuiltin(id) ? widgets[id].title() : titles.value.get(id) ?? ''
}

export interface WidgetPref {
  id: WidgetId
  hidden?: boolean
}
type StoredWidget = { id: WidgetId | typeof LEGACY_METERS; hidden?: boolean }

/** Keep valid plugin positions even while the owning plugin is offline. */
export function normalizeLayout(raw: unknown): StoredWidget[] {
  const entries = new Map<StoredWidget['id'], StoredWidget>()
  for (const row of Array.isArray(raw) ? raw : []) {
    const id = row?.id
    if (typeof id !== 'string' || !(isBuiltin(id) || isDashboardPluginId(id) || id === LEGACY_METERS)) continue
    if (!entries.has(id)) entries.set(id, row.hidden === true ? { id, hidden: true } : { id })
  }
  for (const id of WIDGET_IDS) if (!entries.has(id)) entries.set(id, { id })
  return [...entries.values()]
}

/** Expand the old slot once into independent preferences. Fresh meters
 * precede Shortcuts by default. Other plugin cards follow the built-ins. */
function withPlugins(layout: StoredWidget[], keys: string[], importingHidden = false): StoredWidget[] {
  const rows = layout.slice()
  const seen = new Set(rows.map(w => w.id))
  // Preserve the old position and visibility on first use of the renamed
  // meter. Older daemons can still have their own preference.
  const old = rows.findIndex(w => w.id === LEGACY_QUOTA_METER)
  if (!importingHidden && old >= 0 && !seen.has(QUOTA_METER) && keys.includes(QUOTA_METER)) {
    rows.splice(old + 1, 0, { ...rows[old], id: QUOTA_METER })
    seen.add(QUOTA_METER)
  }
  const legacy = rows.findIndex(w => w.id === LEGACY_METERS)
  const meters: WidgetPref[] = []
  let hasMeter = false
  for (const id of keys) {
    if (!isDashboardPluginId(id)) continue
    const meter = id.startsWith('meter:')
    if (meter) hasMeter = true
    if (seen.has(id)) continue
    seen.add(id)
    if (meter) meters.push(importingHidden || rows[legacy]?.hidden ? { id, hidden: true } : { id })
    else rows.push({ id })
  }
  if (hasMeter && legacy >= 0) rows.splice(legacy, importingHidden ? 0 : 1, ...meters)
  else rows.splice(rows.findIndex(w => w.id === 'keyboard-shortcuts'), 0, ...meters)
  return rows
}

function available(w: StoredWidget): w is WidgetPref {
  return isBuiltin(w.id) || pluginWidgets.value.has(w.id)
}

/** The active layout also lists empty registrations so they can be configured. */
const resolved = computed(() => withPlugins(dashPrefs.layout, [...pluginWidgets.value.keys()]))
export const activeLayout = computed(() => resolved.value.filter(available))

/** The default welcome text; a saved message is the user's own and never translated. */
export function defaultWelcome(): string {
  return t('A quiet place to work.', '安静的工作空间。')
}

/**
 * welcomeText: null uses the default, an empty or blank message hides the
 * heading, anything else is shown as written (line breaks kept).
 */
export function welcomeText(value: string | null): string {
  if (value === null) return defaultWelcome()
  const s = value.replace(/\r\n?/g, '\n')
  return s.trim() === '' ? '' : s
}

const LAYOUT_KEY = 'dashboard'
const WELCOME_KEY = 'dashboardWelcome'
const MAX_WELCOME = 2000

export const dashPrefs = reactive({
  layout: normalizeLayout(null),
  /** null: the default message. */
  welcome: null as string | null,
})

export function loadDashboardPrefs(): void {
  const rows = loadPref<unknown>(LAYOUT_KEY, null)
  const hidden = loadPref<unknown>('hiddenPluginMeters', [])
  const legacy = Array.isArray(hidden) ? hidden.flatMap(id => typeof id === 'string' ? ['meter:' + id] : []) : []
  dashPrefs.layout = withPlugins(normalizeLayout(rows), legacy, true)
  const w = loadPref<unknown>(WELCOME_KEY, null)
  dashPrefs.welcome = typeof w === 'string' ? w.slice(0, MAX_WELCOME) : null
}

export function setLayout(layout: StoredWidget[]): void {
  dashPrefs.layout = normalizeLayout(layout)
  savePref(LAYOUT_KEY, dashPrefs.layout)
  // Storage is best-effort. Retire the old list only after the new layout stuck.
  if (loadPref('hiddenPluginMeters', null) !== null &&
      JSON.stringify(loadPref(LAYOUT_KEY, null)) === JSON.stringify(dashPrefs.layout)) {
    savePref('hiddenPluginMeters', undefined)
  }
}

export function setWelcome(value: string | null): void {
  dashPrefs.welcome = value === null ? null : value.slice(0, MAX_WELCOME)
  savePref(WELCOME_KEY, dashPrefs.welcome)
}

export function resetDashboardPrefs(): void {
  setLayout(withPlugins(normalizeLayout(null), [...pluginWidgets.value.keys()]))
  setWelcome(null)
}

export function enabled(id: WidgetId): boolean {
  const entry = dashPrefs.layout.find(w => w.id === id)
  if (!entry && id === QUOTA_METER) return enabled(LEGACY_QUOTA_METER)
  if (!entry && id.startsWith('meter:')) return !dashPrefs.layout.find(w => w.id === LEGACY_METERS)?.hidden
  return !entry?.hidden
}

export function visibleWidgets(): WidgetId[] {
  return activeLayout.value.filter(w => !w.hidden).map(w => w.id)
}

/** needsHistory: is any history-fed widget shown? */
export function needsHistory(): boolean {
  return HISTORY_WIDGETS.some(enabled)
}

export function toggleWidget(id: WidgetId): void {
  const list = withPlugins(dashPrefs.layout, [...pluginWidgets.value.keys(), id])
  setLayout(list.map((w) => (w.id === id ? (w.hidden ? { id } : { id, hidden: true }) : w)))
}

/** moveWidget moves a widget by `delta` places (clamped). */
export function moveWidget(id: WidgetId, delta: number): void {
  const list = activeLayout.value.slice()
  const i = list.findIndex((w) => w.id === id)
  const j = Math.max(0, Math.min(list.length - 1, i + delta))
  if (i < 0 || i === j) return
  const [w] = list.splice(i, 1)
  list.splice(j, 0, w)
  // Move across visible settings rows only, leaving dormant positions intact.
  let at = 0
  setLayout(resolved.value.map(row => available(row) ? list[at++] : row))
}

/** placeWidget moves a widget to position `index` (clamped), as a drag drops it. */
export function placeWidget(id: WidgetId, index: number): void {
  const i = activeLayout.value.findIndex((w) => w.id === id)
  if (i >= 0) moveWidget(id, index - i)
}

/**
 * dropIndex is where a row dragged from `from` lands: `heights` are the rows'
 * heights in list order and `center` is the dragged row's centre measured
 * from the top of the list. The row passes another once its centre crosses
 * that row's middle where it stood before the drag.
 */
export function dropIndex(heights: readonly number[], from: number, center: number): number {
  let to = from
  let top = 0
  for (let i = 0; i < heights.length; i++) {
    const mid = top + heights[i] / 2
    if (i < from && center < mid && to === from) to = i
    if (i > from && center > mid) to = i
    top += heights[i]
  }
  return to
}
