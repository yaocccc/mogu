import { markRaw, reactive, watch, type Component } from 'vue'
import { language, isLanguage, type Language } from '@/lib/i18n'
import { localId } from '@/lib/id'
import { isThemeId, themeInfo, type ThemeId } from '@/styles/themes'
import { loadPref, savePref } from './prefs'

/**
 * Presentation state: language, theme, toasts, the modal layer stack and the
 * details (inspector) pane. Nothing here is sent to the daemon.
 */

/** The theme preference: "system" or a concrete theme (src/styles/themes.ts). */
export type ThemeName = 'system' | ThemeId
export type ToastLevel = 'info' | 'success' | 'warning' | 'error'

/** The conversation column's widths (its text; padding comes on top). */
export const COLUMN_WIDTHS = [760, 900, 1200] as const
export type ColumnWidth = (typeof COLUMN_WIDTHS)[number]
export const DEFAULT_COLUMN_WIDTH: ColumnWidth = 900
export function isColumnWidth(v: unknown): v is ColumnWidth {
  return (COLUMN_WIDTHS as readonly unknown[]).includes(v)
}

/** Default and limits of the resizable panes, in px. */
export const PANE = {
  sidebar: { default: 288, min: 220, max: 520 },
  inspector: { default: 440, min: 320, max: 900 },
} as const

export interface Toast {
  id: string
  level: ToastLevel
  text: string
  /** Optional title in front of the text (e.g. the session of a notice). */
  title?: string
  until: number
}

export interface Layer {
  id: string
  component: Component
  props: Record<string, unknown>
}

export interface InspectorSpec {
  /** Stable key: opening the same key again replaces the content. */
  key: string
  title: string
  component: Component
  props?: Record<string, unknown>
}

export const ui = reactive({
  theme: 'system' as ThemeName,
  /** Themes used by "system" while the OS is light or dark (saved). */
  systemLight: 'light' as ThemeId,
  systemDark: 'dark' as ThemeId,
  /** The concrete palette in use (theme resolved against the OS). */
  palette: 'light' as ThemeId,
  sidebarSide: 'left' as 'left' | 'right',
  /** Wide screens: the sidebar column is hidden (saved). */
  sidebarHidden: false,
  sidebarWidth: 288,
  /** Show the model's thinking in transcripts (saved; /thoughts). */
  showThinking: true,
  /** Widest the conversation column gets, in px (saved; /width). */
  columnWidth: 900 as ColumnWidth,
  inspectorWidth: 440,
  /** Narrow screens: the sidebar drawer is open. */
  drawerOpen: false,
  toasts: [] as Toast[],
  layers: [] as Layer[],
  /** Stack of inspector pages; the last one is shown. */
  inspector: [] as InspectorSpec[],
})

// ---- language and theme ----

export function setLanguage(l: Language): void {
  language.value = l
  savePref('language', l)
}

export function setTheme(theme: ThemeName): void {
  ui.theme = theme === 'system' || isThemeId(theme) ? theme : 'system'
  savePref('theme', ui.theme)
  applyTheme()
}

/** setSystemThemes picks the themes "system" uses for a light and a dark OS. */
export function setSystemThemes(light: ThemeId, dark: ThemeId): void {
  if (themeInfo(light)?.dark === false) ui.systemLight = light
  if (themeInfo(dark)?.dark === true) ui.systemDark = dark
  savePref('systemThemes', { light: ui.systemLight, dark: ui.systemDark })
  applyTheme()
}

function prefersDark(): boolean {
  return typeof window !== 'undefined' && !!window.matchMedia?.('(prefers-color-scheme: dark)').matches
}

/** resolveTheme is the palette the preference stands for right now. */
export function resolveTheme(theme: ThemeName = ui.theme): ThemeId {
  if (theme !== 'system') return isThemeId(theme) ? theme : 'light'
  return prefersDark() ? ui.systemDark : ui.systemLight
}

let followingOS = false

/**
 * applyTheme writes <html data-theme> (the preference) and data-palette (the
 * palette in use), and follows OS light/dark changes while "system" is set.
 */
export function applyTheme(): void {
  ui.palette = resolveTheme()
  if (typeof document === 'undefined') return
  document.documentElement.dataset.theme = ui.theme
  document.documentElement.dataset.palette = ui.palette
  if (!followingOS && typeof window !== 'undefined' && window.matchMedia) {
    followingOS = true
    window.matchMedia('(prefers-color-scheme: dark)').addEventListener?.('change', () => applyTheme())
  }
}

export function setSidebarSide(side: 'left' | 'right'): void {
  ui.sidebarSide = side
  savePref('sidebarSide', side)
}

/** setSidebarHidden hides or shows the sidebar column on wide screens. */
export function setSidebarHidden(hidden: boolean): void {
  ui.sidebarHidden = hidden
  savePref('sidebarHidden', hidden)
}

/**
 * setColumnWidth sets the widest the conversation column gets (saved). The
 * column follows --mg-column on <html> (see COLUMN_CLASS in src/ext).
 */
export function setColumnWidth(px: ColumnWidth): void {
  ui.columnWidth = px
  savePref('columnWidth', px)
  applyColumnWidth()
}

export function applyColumnWidth(): void {
  if (typeof document !== 'undefined') document.documentElement.style.setProperty('--mg-column', ui.columnWidth + 'px')
}

/** setShowThinking shows or hides thinking in every transcript (saved). */
export function setShowThinking(show: boolean): void {
  ui.showThinking = show
  savePref('showThinking', show)
}

/** loadUIPrefs reads saved presentation preferences (call once at start). */
export function loadUIPrefs(): void {
  const l = loadPref<unknown>('language', null)
  if (isLanguage(l)) language.value = l
  const th = loadPref<unknown>('theme', 'system')
  ui.theme = isThemeId(th) ? th : 'system'
  const sys = loadPref<{ light?: unknown; dark?: unknown } | null>('systemThemes', null)
  ui.systemLight = isThemeId(sys?.light) && themeInfo(sys.light)?.dark === false ? sys.light : 'light'
  ui.systemDark = isThemeId(sys?.dark) && themeInfo(sys.dark)?.dark === true ? sys.dark : 'dark'
  ui.sidebarSide = loadPref<unknown>('sidebarSide', 'left') === 'right' ? 'right' : 'left'
  ui.sidebarHidden = loadPref<unknown>('sidebarHidden', false) === true
  ui.showThinking = loadPref<unknown>('showThinking', true) !== false
  const cw = loadPref<unknown>('columnWidth', DEFAULT_COLUMN_WIDTH)
  ui.columnWidth = isColumnWidth(cw) ? cw : DEFAULT_COLUMN_WIDTH
  const sw = Number(loadPref('sidebarWidth', PANE.sidebar.default))
  ui.sidebarWidth = Number.isFinite(sw) ? clampPane('sidebar', sw) : PANE.sidebar.default
  const iw = Number(loadPref('inspectorWidth', PANE.inspector.default))
  ui.inspectorWidth = Number.isFinite(iw) ? clampPane('inspector', iw) : PANE.inspector.default
  applyTheme()
  applyColumnWidth()
  if (typeof document !== 'undefined') document.documentElement.lang = language.value === 'zh' ? 'zh-CN' : 'en'
}

watch(language, (l) => {
  if (typeof document !== 'undefined') document.documentElement.lang = l === 'zh' ? 'zh-CN' : 'en'
})

// ---- toasts ----

const toastTimers = new Map<string, ReturnType<typeof setTimeout>>()

export function toast(level: ToastLevel, text: string, opts: { title?: string; ms?: number } = {}): string {
  const ms = opts.ms ?? (level === 'error' ? 8000 : level === 'warning' ? 6000 : 3500)
  const id = localId('toast')
  ui.toasts.push({ id, level, text, title: opts.title, until: Date.now() + ms })
  if (ui.toasts.length > 5) dismissToast(ui.toasts[0].id)
  toastTimers.set(id, setTimeout(() => dismissToast(id), ms))
  return id
}

export function dismissToast(id: string): void {
  clearTimeout(toastTimers.get(id))
  toastTimers.delete(id)
  const i = ui.toasts.findIndex((t) => t.id === id)
  if (i >= 0) ui.toasts.splice(i, 1)
}

// ---- layers (modals, sheets) ----

/** openLayer shows a component above everything (closed by closeLayer or Esc). */
export function openLayer(component: Component, props: Record<string, unknown> = {}): string {
  const id = localId('layer')
  ui.layers.push({ id, component: markRaw(component), props })
  return id
}

export function closeLayer(id?: string): void {
  if (id === undefined) {
    ui.layers.pop()
    return
  }
  const i = ui.layers.findIndex((l) => l.id === id)
  if (i >= 0) ui.layers.splice(i, 1)
}

export function closeAllLayers(): void {
  ui.layers.splice(0)
}

// ---- inspector (details pane) ----

/** openInspector replaces the pane's pages with one page. */
export function openInspector(spec: InspectorSpec): void {
  ui.inspector.splice(0, ui.inspector.length, { ...spec, component: markRaw(spec.component) })
}

/** pushInspector opens a nested page (Back returns to the previous one). */
export function pushInspector(spec: InspectorSpec): void {
  ui.inspector.push({ ...spec, component: markRaw(spec.component) })
}

/** backInspector closes the top page; the pane closes with its last page. */
export function backInspector(): void {
  ui.inspector.pop()
}

export function closeInspector(): void {
  ui.inspector.splice(0)
}

function clampPane(which: keyof typeof PANE, px: number): number {
  return Math.round(Math.min(PANE[which].max, Math.max(PANE[which].min, px)))
}

/** resetPaneWidth puts a pane back to its default width (saved). */
export function resetPaneWidth(which: keyof typeof PANE): void {
  setPaneWidth(which, PANE[which].default)
}

export function setPaneWidth(which: 'sidebar' | 'inspector', px: number): void {
  if (which === 'sidebar') {
    ui.sidebarWidth = clampPane('sidebar', px)
    savePref('sidebarWidth', ui.sidebarWidth)
  } else {
    ui.inspectorWidth = clampPane('inspector', px)
    savePref('inspectorWidth', ui.inspectorWidth)
  }
}
