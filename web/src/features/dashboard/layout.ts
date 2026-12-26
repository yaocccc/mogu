import { computed, reactive } from 'vue'
import { isDashboardPluginId, pluginWidgets, widgetTitle, type DashboardPluginId } from '@/stores/pluginWidgets'
import { loadPref, savePref } from '@/stores/prefs'
import { t } from '@/lib/i18n'
import { registerTestReset } from '@/lib/testReset'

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

/** Keep valid plugin positions even while the owning plugin is offline. */
export function normalizeLayout(raw: unknown): WidgetPref[] {
  const entries = new Map<WidgetId, WidgetPref>()
  for (const row of Array.isArray(raw) ? raw : []) {
    const id = row?.id
    if (typeof id !== 'string' || !(isBuiltin(id) || isDashboardPluginId(id))) continue
    if (!entries.has(id)) entries.set(id, row.hidden === true ? { id, hidden: true } : { id })
  }
  for (const id of WIDGET_IDS) if (!entries.has(id)) entries.set(id, { id })
  return [...entries.values()]
}

/** Fresh meters precede Shortcuts. Other plugin cards follow the built-ins. */
function withPlugins(layout: WidgetPref[], keys: string[]): WidgetPref[] {
  const rows = layout.slice()
  const seen = new Set(rows.map(w => w.id))
  const meters: WidgetPref[] = []
  for (const id of keys) {
    if (!isDashboardPluginId(id)) continue
    const meter = id.startsWith('meter:')
    if (seen.has(id)) continue
    seen.add(id)
    if (meter) meters.push({ id })
    else rows.push({ id })
  }
  rows.splice(rows.findIndex(w => w.id === 'keyboard-shortcuts'), 0, ...meters)
  return rows
}

/** The active layout also lists empty registrations so they can be configured. */
const resolved = computed(() => withPlugins(dashPrefs.layout, [...pluginWidgets.value.keys()]))
const available = (w: WidgetPref) => isBuiltin(w.id) || pluginWidgets.value.has(w.id)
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
  dashPrefs.layout = normalizeLayout(rows)
  const w = loadPref<unknown>(WELCOME_KEY, null)
  dashPrefs.welcome = typeof w === 'string' ? w.slice(0, MAX_WELCOME) : null
}

export function setLayout(layout: WidgetPref[]): void {
  dashPrefs.layout = normalizeLayout(layout)
  savePref(LAYOUT_KEY, dashPrefs.layout)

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

registerTestReset(() => {
  dashPrefs.layout = normalizeLayout(null)
  dashPrefs.welcome = null
})
