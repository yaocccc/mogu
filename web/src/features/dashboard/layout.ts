import { reactive } from 'vue'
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
  'project-activity', 'weekly-activity', 'plugin-meters', 'keyboard-shortcuts',
] as const
export type WidgetId = (typeof WIDGET_IDS)[number]

/** Title, icon and whether a widget needs the history scan. */
export const widgets = {
  activity: { title: () => t('Activity', '活动'), icon: 'calendar', history: true },
  today: { title: () => t('Today', '今日'), icon: 'sun', history: true },
  worktree: { title: () => t('Worktree', '工作区'), icon: 'branch', history: false },
  'model-usage': { title: () => t('Model usage', '模型使用'), icon: 'cpu', history: true },
  'token-usage': { title: () => t('Token usage', 'Token 用量'), icon: 'coins', history: true },
  'project-activity': { title: () => t('Project activity', '项目活动'), icon: 'folder', history: true },
  'weekly-activity': { title: () => t('Weekly activity', '每周活动'), icon: 'chart', history: true },
  'plugin-meters': { title: () => t('Plugin meters', '插件仪表'), icon: 'gauge', history: false },
  'keyboard-shortcuts': { title: () => t('Shortcuts', '快捷键'), icon: 'keyboard', history: false },
} as const satisfies Record<WidgetId, { title: () => string; icon: string; history: boolean }>
export const HISTORY_WIDGETS: readonly WidgetId[] = WIDGET_IDS.filter(id => widgets[id].history)
export const widgetName = (id: WidgetId) => widgets[id]?.title?.()

export interface WidgetPref {
  id: WidgetId
  hidden?: boolean
}

export function isWidgetId(v: unknown): v is WidgetId {
  return typeof v === 'string' && Object.hasOwn(widgets, v)
}

/**
 * normalizeLayout returns a fresh, complete layout: the first occurrence of
 * a known id wins, unknown entries are dropped and missing widgets are
 * appended, shown, in the default order.
 */
export function normalizeLayout(raw: unknown): WidgetPref[] {
  const entries = new Map<WidgetId, WidgetPref>()
  for (const row of Array.isArray(raw) ? raw : []) {
    const id = row?.id
    if (isWidgetId(id) && !entries.has(id)) entries.set(id, row.hidden === true ? { id, hidden: true } : { id })
  }
  for (const id of WIDGET_IDS) if (!entries.has(id)) entries.set(id, { id })
  return [...entries.values()]
}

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
  dashPrefs.layout = normalizeLayout(loadPref<unknown>(LAYOUT_KEY, null))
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
  setLayout([])
  setWelcome(null)
}

export function enabled(id: WidgetId): boolean {
  return !dashPrefs.layout.find((w) => w.id === id)?.hidden
}

export function visibleWidgets(): WidgetId[] {
  return dashPrefs.layout.filter((w) => !w.hidden).map((w) => w.id)
}

/** needsHistory: is any history-fed widget shown? */
export function needsHistory(): boolean {
  return HISTORY_WIDGETS.some(enabled)
}

export function toggleWidget(id: WidgetId): void {
  setLayout(dashPrefs.layout.map((w) => (w.id === id ? (w.hidden ? { id } : { id, hidden: true }) : w)))
}

/** moveWidget moves a widget by `delta` places (clamped). */
export function moveWidget(id: WidgetId, delta: number): void {
  const list = dashPrefs.layout.slice()
  const i = list.findIndex((w) => w.id === id)
  const j = Math.max(0, Math.min(list.length - 1, i + delta))
  if (i < 0 || i === j) return
  const [w] = list.splice(i, 1)
  list.splice(j, 0, w)
  setLayout(list)
}

/** placeWidget moves a widget to position `index` (clamped), as a drag drops it. */
export function placeWidget(id: WidgetId, index: number): void {
  const i = dashPrefs.layout.findIndex((w) => w.id === id)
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
