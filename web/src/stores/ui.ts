import { markRaw, reactive, watch, type Component } from 'vue'
import type { ToolCardProps } from '@/ext'
import { truncate } from '@/lib/format'
import { copyText } from '@/lib/clipboard'
import { language, isLanguage, t, type Language } from '@/lib/i18n'
import { narrow, phoneKeyboard } from '@/lib/media'
import { localId } from '@/lib/id'
import { registerTestReset } from '@/lib/testReset'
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
  /** Wide screens: the sidebar column is hidden (saved). */
  sidebarHidden: false,
  sidebarWidth: 288,
  /** Show the model's thinking in transcripts (saved; Settings). */
  showThinking: true,
  enterNewline: phoneKeyboard.value,
  /** Widest the conversation column gets, in px (saved). */
  columnWidth: 900 as ColumnWidth,
  inspectorWidth: 440,
  /** Narrow screens: the sidebar drawer is open. */
  drawerOpen: false,
  toasts: [] as Toast[],
  layers: [] as Layer[],
  /** Stack of inspector pages; the last one is shown. */
  inspector: [] as InspectorSpec[],
  /** Bumped by shared actions that should move focus into the input. */
  inputFocus: 0,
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
let osMedia: MediaQueryList | null = null
const onOSThemeChange = () => applyTheme()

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
    osMedia = window.matchMedia('(prefers-color-scheme: dark)')
    osMedia.addEventListener?.('change', onOSThemeChange)
  }
}

function preference<K extends 'sidebarHidden' | 'showThinking' | 'columnWidth' | 'enterNewline'>(key: K, apply?: () => void) {
  return (value: typeof ui[K]) => {
    ui[key] = value
    savePref(key, value)
    apply?.()
  }
}

/** setSidebarHidden hides or shows the sidebar column on wide screens. */
export const setSidebarHidden = preference('sidebarHidden')
/** Show or hide thinking in every transcript. */
export const setShowThinking = preference('showThinking')
export const setEnterNewline = preference('enterNewline')
/** The column follows --mg-column on <html> (see COLUMN_CLASS in src/ext). */
export const setColumnWidth = preference('columnWidth', applyColumnWidth)

/** Opening and toggling the sidebar address the drawer on phones. */
export function toggleSidebar() {
  if (narrow.value) ui.drawerOpen = !ui.drawerOpen
  else setSidebarHidden(!ui.sidebarHidden)
}
export function revealSidebar() {
  if (narrow.value ? !ui.drawerOpen : ui.sidebarHidden) toggleSidebar()
}
export function closeDrawer() {
  if (narrow.value) ui.drawerOpen = false
}

export function applyColumnWidth(): void {
  if (typeof document !== 'undefined') document.documentElement.style.setProperty('--mg-column', ui.columnWidth + 'px')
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
  ui.sidebarHidden = loadPref<unknown>('sidebarHidden', false) === true
  ui.showThinking = loadPref<unknown>('showThinking', true) !== false
  // Device capabilities only select the initial default, never a different saved preference.
  const enter = loadPref<unknown>('enterNewline', null)
  ui.enterNewline = typeof enter === 'boolean' ? enter : phoneKeyboard.value
  const cw = loadPref<unknown>('columnWidth', DEFAULT_COLUMN_WIDTH)
  ui.columnWidth = isColumnWidth(cw) ? cw : DEFAULT_COLUMN_WIDTH
  for (const pane of ['sidebar', 'inspector'] as const) {
    const key = `${pane}Width` as const
    const px = Number(loadPref(key, PANE[pane].default))
    ui[key] = Number.isFinite(px) ? clampPane(pane, px) : PANE[pane].default
  }
  applyTheme()
  applyColumnWidth()
  applyLanguage()
}

function applyLanguage() {
  if (typeof document !== 'undefined') document.documentElement.lang = language.value === 'zh' ? 'zh-CN' : 'en'
}
watch(language, applyLanguage)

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
  removeById(ui.toasts, id)
}

function removeById(list: { id: string }[], id: string) {
  const i = list.findIndex(item => item.id === id)
  if (i >= 0) list.splice(i, 1)
}

export async function copy(text: string, what?: string): Promise<void> {
  const ok = await copyText(text)
  const copied = what ? t('Copied ', '已复制') + what : t('Copied', '已复制')
  toast(ok ? 'success' : 'error', ok ? copied : t('Copy failed', '复制失败'), { ms: 1500 })
}

// ---- layers (modals, sheets) ----

/** openLayer shows a component above everything (closed by closeLayer or Esc). */
export function openLayer(component: Component, props: Record<string, unknown> = {}): string {
  const id = localId('layer')
  ui.layers.push({ id, component: markRaw(component), props })
  return id
}

export function closeLayer(id?: string): void {
  if (id === undefined) ui.layers.pop()
  else removeById(ui.layers, id)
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

/** A tool opened from a read-only view stacks above it so Back returns to the previous page. */
export function inspectTool({ item, tab, session, readonly }: ToolCardProps, label: string, component: Component): void {
  const name = item.toolName || t('Tool', '工具')
  const show = readonly && !tab ? pushInspector : openInspector
  show({
    key: item.id ? 'tool:' + item.id : localId('tool-summary'),
    title: label ? name + ' · ' + truncate(label, 60) : name,
    component,
    props: { item, tab, session, readonly },
  })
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
  const key = `${which}Width` as const
  ui[key] = clampPane(which, px)
  savePref(key, ui[key])
}

registerTestReset(() => {
  for (const timer of toastTimers.values()) clearTimeout(timer)
  toastTimers.clear()
  osMedia?.removeEventListener?.('change', onOSThemeChange)
  osMedia = null
  followingOS = false
}, 'teardown')

registerTestReset(() => {
  ui.theme = 'system'
  ui.systemLight = 'light'
  ui.systemDark = 'dark'
  ui.palette = 'light'
  ui.sidebarHidden = false
  ui.sidebarWidth = PANE.sidebar.default
  ui.showThinking = true
  ui.enterNewline = phoneKeyboard.value
  ui.columnWidth = DEFAULT_COLUMN_WIDTH
  ui.inspectorWidth = PANE.inspector.default
  ui.drawerOpen = false
  ui.toasts.splice(0)
  ui.layers.splice(0)
  ui.inspector.splice(0)
  ui.inputFocus = 0
  if (typeof document !== 'undefined') {
    delete document.documentElement.dataset.theme
    delete document.documentElement.dataset.palette
    document.documentElement.style.removeProperty('--mg-column')
  }
})
